package batch

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelmetric "go.opentelemetry.io/otel/metric"
	"go.uber.org/zap"
)

// bufferPressureGauges exports chip_ingress.batch.buffered_messages and
// chip_ingress.batch.buffered_bytes for the started batch clients of this
// process, aggregated per client_name, through one callback per meter
// provider, registered on the current global provider when the first client
// starts under it.
//
// One aggregate callback, not one per client: two clients sharing a
// client_name (or both unnamed) would observe the same series and OTel keeps
// the last observation, letting an idle client hide a full queue. Aggregating
// makes the shared series a deliberate total instead.
//
// Registered on Start, never on construction, so a discarded client that
// never started is not retained by the meter. Started clients are held until
// Stop: a client started and then abandoned without Stop is retained here,
// but such a client already leaks its batcher goroutine and gRPC connection,
// so the registry entry is not the leak that matters — callers own the Stop.
//
// The callback is never unregistered: Unregister on a registration made
// through the global provider can deadlock against the first
// otel.SetMeterProvider call, while a swapped-out provider's callback becomes
// garbage together with that provider.
var bufferPressureGauges bufferPressure

type bufferPressure struct {
	// regMu serializes registration and records which provider the callback
	// is registered against. It must never be held by observe: the SDK
	// invokes callbacks while holding its pipeline lock, so observe blocking
	// on regMu while start holds it across an OTel call would deadlock the
	// two.
	regMu sync.Mutex
	// provider intentionally holds a strong reference to the last provider
	// it registered against — one object, bounded. A Start before the first
	// otel.SetMeterProvider registers on the delegating placeholder, which
	// the install later migrates to the real provider; the next Start then
	// sees a different provider and registers again, leaving two callbacks
	// with identical values. Same on A → B → A flips. Harmless duplicate
	// observations; cheaper than deduplicating across a layer we cannot
	// compare through.
	provider otelmetric.MeterProvider

	mu      sync.RWMutex
	clients map[*Client]struct{}
}

// start adds c to the registry, registering the gauges and the callback on
// the current global meter provider if they are not registered there yet.
func (p *bufferPressure) start(c *Client) {
	p.regMu.Lock()
	if mp := otel.GetMeterProvider(); p.provider != mp {
		if p.register(mp, c.log) {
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
func (p *bufferPressure) register(mp otelmetric.MeterProvider, log *zap.SugaredLogger) bool {
	meter := mp.Meter("chipingress/batch_client")
	msgs, err := meter.Int64ObservableGauge(
		"chip_ingress.batch.buffered_messages",
		otelmetric.WithDescription("Messages currently waiting in the batch client buffer"),
		otelmetric.WithUnit("{message}"),
	)
	if err != nil {
		log.Warnw("failed to create buffered_messages gauge", "error", err)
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
		log.Warnw("failed to create buffered_bytes gauge", "error", err)
		return false
	}
	// The callback captures its own gauges instead of reading shared fields:
	// a later registration on a different provider must not rewrite what an
	// older provider's callback observes. With shared handles, a provider
	// swap while the old provider still collects would drop its observations
	// (the SDK only accepts the instruments a callback registered) and race
	// on the shared fields.
	observe := func(_ context.Context, o otelmetric.Observer) error {
		return p.observe(o, msgs, buffered)
	}
	if _, err := meter.RegisterCallback(observe, msgs, buffered); err != nil {
		log.Warnw("failed to register buffer pressure callback", "error", err)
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

// observe reports buffer pressure summed across live clients per
// client_name, through the gauges of one specific registration. Each
// registration captures its own gauges, so a provider swap leaves older
// callbacks observing their own instruments: the two series are merely
// duplicated (identical values) while both providers live, never wrong.
func (p *bufferPressure) observe(o otelmetric.Observer, msgs, buffered otelmetric.Int64ObservableGauge) error {
	// mu only, never regMu (see bufferPressure).
	p.mu.RLock()
	defer p.mu.RUnlock()

	// Keyed by client_name, not by client: same-name (or unnamed) clients
	// sum into one bucket, so the shared series is a deliberate total
	// instead of a last-visited-wins value.
	type pressure struct{ msgs, buffered int64 }
	totals := make(map[string]pressure, len(p.clients))
	for c := range p.clients {
		t := totals[c.clientName] // unseen name: zero value, no nil check
		t.msgs += int64(len(c.messageBuffer))
		t.buffered += c.bufferedBytes.Load()
		totals[c.clientName] = t
	}
	for name, t := range totals {
		var opts []otelmetric.ObserveOption
		if name != "" {
			opts = append(opts, otelmetric.WithAttributes(attribute.String("client_name", name)))
		}
		o.ObserveInt64(msgs, t.msgs, opts...)
		o.ObserveInt64(buffered, t.buffered, opts...)
	}
	return nil
}
