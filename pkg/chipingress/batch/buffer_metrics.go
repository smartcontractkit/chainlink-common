package batch

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelmetric "go.opentelemetry.io/otel/metric"
)

// bufferPressureGauges exports chip_ingress.batch.buffered_messages and
// chip_ingress.batch.buffered_bytes for the started batch clients of this
// process, aggregated per client_name, from one callback registered on the
// current global meter provider when the first client starts.
//
// One aggregate callback, not one per client: two clients sharing a
// client_name (or both unnamed) would observe the same series and OTel keeps
// the last observation, letting an idle client hide a full queue. Aggregating
// makes the shared series a deliberate total instead.
//
// Registered on Start, never on construction, so a discarded client that
// never started is not retained by the meter. The callback is never
// unregistered: Unregister on a registration made through the global provider
// can deadlock against the first otel.SetMeterProvider call, while a
// swapped-out provider's callback becomes garbage together with that provider.
var bufferPressureGauges bufferPressure

type bufferPressure struct {
	// regMu serializes registration and guards provider/msgs/bytes. It must
	// never be held by observe: the SDK invokes callbacks while holding its
	// pipeline lock, so observe blocking on regMu while start holds it across
	// an OTel call would deadlock the two.
	regMu    sync.Mutex
	provider otelmetric.MeterProvider // provider whose meter carries the callback; nil until first Start
	msgs     otelmetric.Int64ObservableGauge
	bytes    otelmetric.Int64ObservableGauge

	mu      sync.RWMutex
	clients map[*Client]struct{}
}

// start adds c to the registry, registering the gauges and the callback on
// the current global meter provider if they are not registered there yet.
func (p *bufferPressure) start(c *Client) {
	p.regMu.Lock()
	if mp := otel.GetMeterProvider(); p.provider != mp {
		if p.register(mp, c) {
			p.provider = mp
		}
	}
	p.regMu.Unlock()

	p.mu.Lock()
	if p.clients == nil {
		p.clients = make(map[*Client]struct{})
	}
	p.clients[c] = struct{}{}
	p.mu.Unlock()
}

// register creates the gauges and the callback on mp's meter. Called with
// regMu held and mu NOT held (see bufferPressure).
func (p *bufferPressure) register(mp otelmetric.MeterProvider, c *Client) bool {
	meter := mp.Meter("chipingress/batch_client")
	msgs, err := meter.Int64ObservableGauge(
		"chip_ingress.batch.buffered_messages",
		otelmetric.WithDescription("Messages currently waiting in the batch client buffer"),
		otelmetric.WithUnit("{message}"),
	)
	if err != nil {
		c.log.Warnw("failed to create buffered_messages gauge", "error", err)
		return false
	}
	buffered, err := meter.Int64ObservableGauge(
		"chip_ingress.batch.buffered_bytes",
		// Reserved, not "unsent": a published message holds its reservation
		// until its callback returns, and 0 means untracked (no byte budget
		// set), not an idle buffer.
		otelmetric.WithDescription("Bytes reserved by accepted messages whose callbacks have not run; 0 (untracked) unless WithMaxBufferedBytes is set"),
		otelmetric.WithUnit("By"),
	)
	if err != nil {
		c.log.Warnw("failed to create buffered_bytes gauge", "error", err)
		return false
	}
	// Written before RegisterCallback: the SDK's pipeline lock then orders
	// the writes before any collection that invokes observe.
	p.msgs, p.bytes = msgs, buffered
	if _, err := meter.RegisterCallback(p.observe, msgs, buffered); err != nil {
		c.log.Warnw("failed to register buffer pressure callback", "error", err)
		return false
	}
	return true
}

// stop removes c from the registry; its pressure is then no longer observed
// at all (a name with no live client reports nothing, not zero).
func (p *bufferPressure) stop(c *Client) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.clients, c)
}

// observe sums buffer pressure across live clients per client_name.
func (p *bufferPressure) observe(_ context.Context, o otelmetric.Observer) error {
	// mu only, never regMu (see bufferPressure).
	p.mu.RLock()
	defer p.mu.RUnlock()

	type pressure struct{ msgs, buffered int64 }
	totals := make(map[string]*pressure, len(p.clients))
	for c := range p.clients {
		t := totals[c.clientName]
		if t == nil {
			t = &pressure{}
			totals[c.clientName] = t
		}
		t.msgs += int64(len(c.messageBuffer))
		t.buffered += c.bufferedBytes.Load()
	}
	for name, t := range totals {
		var opts []otelmetric.ObserveOption
		if name != "" {
			opts = append(opts, otelmetric.WithAttributes(attribute.String("client_name", name)))
		}
		o.ObserveInt64(p.msgs, t.msgs, opts...)
		o.ObserveInt64(p.bytes, t.buffered, opts...)
	}
	return nil
}
