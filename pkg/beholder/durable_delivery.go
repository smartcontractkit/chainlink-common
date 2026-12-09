package beholder

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"go.opentelemetry.io/otel/attribute"
	otellog "go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkresource "go.opentelemetry.io/otel/sdk/resource"
)

const durableResultKey = "chainlink.durable.result"

// DurableDelivery delivers persisted events through the client's OTel log exporter.
type DurableDelivery struct {
	logger    otellog.Logger
	provider  *sdklog.LoggerProvider
	processor *durableProcessor
	next      atomic.Int64
}

type durableProcessor struct {
	exporter sdklog.Exporter
	results  sync.Map
}

func (p *durableProcessor) Enabled(context.Context, sdklog.EnabledParameters) bool {
	return true
}

func (p *durableProcessor) OnEmit(ctx context.Context, record *sdklog.Record) error {
	var id int64
	attrs := make([]attribute.KeyValue, 0, record.AttributesLen())
	record.WalkAttributes(func(kv attribute.KeyValue) bool {
		if kv.Key == attribute.Key(durableResultKey) {
			id = kv.Value.AsInt64()
			return true
		}
		attrs = append(attrs, kv)
		return true
	})
	filtered := *record
	filtered.SetAttributes(attrs...)
	err := p.exporter.Export(ctx, []sdklog.Record{filtered})
	if v, ok := p.results.Load(id); ok {
		v.(chan error) <- err
	}
	return nil
}

func (p *durableProcessor) Shutdown(context.Context) error {
	return nil
}

func (p *durableProcessor) ForceFlush(context.Context) error {
	return nil
}

// NewDurableDelivery returns a delivery backed by the client's OTel log exporter.
func (c *Client) NewDurableDelivery() (*DurableDelivery, error) {
	if c.logExporter == nil {
		return nil, errors.New("beholder: durable delivery is unavailable")
	}
	resource, err := newMessageLoggerResource(c.baseResource)
	if err != nil {
		return nil, err
	}
	processor := &durableProcessor{exporter: c.logExporter}
	provider := sdklog.NewLoggerProvider(
		sdklog.WithResource(resource),
		sdklog.WithProcessor(processor),
	)
	return &DurableDelivery{
		logger:    provider.Logger(defaultPackageName),
		provider:  provider,
		processor: processor,
	}, nil
}

// Emit exports one record and returns the exporter error.
func (d *DurableDelivery) Emit(ctx context.Context, body []byte, attrKVs ...any) error {
	msg := NewMessage(body, attrKVs...)
	if err := msg.Validate(); err != nil {
		return err
	}
	id := d.next.Add(1)
	result := make(chan error, 1)
	d.processor.results.Store(id, result)
	defer d.processor.results.Delete(id)
	msg.AddAttributes(durableResultKey, id)
	d.logger.Emit(ctx, msg.OtelRecord())
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close shuts down the delivery's logger provider.
func (d *DurableDelivery) Close() error {
	return d.provider.Shutdown(context.Background())
}

func newMessageLoggerResource(base *sdkresource.Resource) (*sdkresource.Resource, error) {
	return sdkresource.Merge(
		sdkresource.NewSchemaless(attribute.String(AttrKeyDataType, "custom_message")),
		base,
	)
}
