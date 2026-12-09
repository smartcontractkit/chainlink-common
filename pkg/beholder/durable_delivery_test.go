package beholder

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkresource "go.opentelemetry.io/otel/sdk/resource"
)

type durableTestExporter struct {
	mu      sync.Mutex
	records []sdklog.Record
	err     error
}

func (e *durableTestExporter) Export(_ context.Context, records []sdklog.Record) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.records = append(e.records, records...)
	return e.err
}

func (e *durableTestExporter) Shutdown(context.Context) error {
	return nil
}

func (e *durableTestExporter) ForceFlush(context.Context) error {
	return nil
}

func newDurableTestDelivery(t *testing.T, exporter sdklog.Exporter) *DurableDelivery {
	t.Helper()
	client := &Client{logExporter: exporter, baseResource: sdkresource.Empty()}
	delivery, err := client.NewDurableDelivery()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, delivery.Close()) })
	return delivery
}

func TestDurableDeliveryEmit(t *testing.T) {
	exporter := &durableTestExporter{}
	delivery := newDurableTestDelivery(t, exporter)

	body := []byte("payload")
	err := delivery.Emit(t.Context(), body,
		AttrKeyDataSchema, "schema",
		AttrKeyDomain, "platform",
		AttrKeyEntity, "entity",
		"emitter", "DurableEmitter",
	)
	require.NoError(t, err)
	require.Len(t, exporter.records, 1)

	attrs := map[string]string{}
	exporter.records[0].WalkAttributes(func(kv attribute.KeyValue) bool {
		attrs[string(kv.Key)] = kv.Value.AsString()
		return true
	})
	assert.Equal(t, "schema", attrs[AttrKeyDataSchema])
	assert.Equal(t, "platform", attrs[AttrKeyDomain])
	assert.Equal(t, "entity", attrs[AttrKeyEntity])
	assert.Equal(t, "DurableEmitter", attrs["emitter"])
	assert.NotContains(t, attrs, durableResultKey)
}

func TestDurableDeliveryEmitExporterError(t *testing.T) {
	exporterErr := errors.New("export failed")
	exporter := &durableTestExporter{err: exporterErr}
	delivery := newDurableTestDelivery(t, exporter)

	err := delivery.Emit(t.Context(), []byte("payload"),
		AttrKeyDataSchema, "schema",
		AttrKeyDomain, "platform",
		AttrKeyEntity, "entity",
	)
	require.ErrorIs(t, err, exporterErr)
}

func TestDurableDeliveryEmitValidationError(t *testing.T) {
	delivery := newDurableTestDelivery(t, &durableTestExporter{})

	err := delivery.Emit(t.Context(), []byte("payload"),
		AttrKeyDomain, "platform",
		AttrKeyEntity, "entity",
	)
	require.Error(t, err)
}
