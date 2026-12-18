package beholder

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// TestCreateConfigMetricAttributes pins the options exposed on the
// beholder.config.info gauge. Operators read effective tuning values (notably
// the metric export batch size) from this gauge alone, so every scalar option
// the client uses must be present and must report the configured value.
func TestCreateConfigMetricAttributes(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MetricExportBatchSize = 2000
	cfg.MetricCardinalityLimit = 1234
	cfg.LogExportTimeout = 7 * time.Second
	cfg.EmitterExportTimeout = 8 * time.Second
	cfg.ChipIngressBatchEmitterEnabled = true
	cfg.ChipDomainEmittersEnabled = true
	cfg.ChipIngressBufferSize = 111
	cfg.ChipIngressMaxBatchSize = 222
	cfg.ChipIngressSendInterval = 333 * time.Millisecond
	cfg.ChipIngressSendTimeout = 4 * time.Second
	cfg.ChipIngressDrainTimeout = 5 * time.Second
	cfg.ChipIngressMaxConcurrentSends = 6
	cfg.ChipIngressMaxGRPCRequestSize = 777
	cfg.AuthHeadersTTL = 9 * time.Minute
	cfg.AuthHeaders = map[string]string{"authorization": "must-not-be-exported"}

	mp := sdkmetric.NewMeterProvider()
	_, attrs, err := createConfigMetric(mp.Meter("test"), cfg)
	require.NoError(t, err)
	got := attribute.NewSet(attrs...)

	for k, want := range map[string]int64{
		"metric_export_batch_size":           2000,
		"metric_cardinality_limit":           1234,
		"log_export_max_batch_size":          512,
		"log_max_queue_size":                 2048,
		"emitter_export_max_batch_size":      512,
		"emitter_max_queue_size":             2048,
		"chip_ingress_buffer_size":           111,
		"chip_ingress_max_batch_size":        222,
		"chip_ingress_max_concurrent_sends":  6,
		"chip_ingress_max_grpc_request_size": 777,
	} {
		v, ok := got.Value(attribute.Key(k))
		require.Truef(t, ok, "attribute %q missing from beholder.config.info", k)
		assert.Equalf(t, want, v.AsInt64(), "attribute %q", k)
	}

	for k, want := range map[string]string{
		"metric_reader_interval":     "1s",
		"metric_compressor":          "gzip",
		"log_export_interval":        "1s",
		"log_export_timeout":         "7s",
		"emitter_export_interval":    "1s",
		"emitter_export_timeout":     "8s",
		"chip_ingress_send_interval": "333ms",
		"chip_ingress_send_timeout":  "4s",
		"chip_ingress_drain_timeout": "5s",
		"auth_headers_ttl":           "9m0s",
	} {
		v, ok := got.Value(attribute.Key(k))
		require.Truef(t, ok, "attribute %q missing from beholder.config.info", k)
		assert.Equalf(t, want, v.AsString(), "attribute %q", k)
	}

	for k, want := range map[string]bool{
		"log_streaming_enabled":              true,
		"log_batch_processor":                true,
		"chip_ingress_batch_emitter_enabled": true,
		"chip_domain_emitters_enabled":       true,
	} {
		v, ok := got.Value(attribute.Key(k))
		require.Truef(t, ok, "attribute %q missing from beholder.config.info", k)
		assert.Equalf(t, want, v.AsBool(), "attribute %q", k)
	}

	// Credentials must never be exported.
	_, ok := got.Value("auth_headers")
	assert.False(t, ok, "auth_headers must not be exported on beholder.config.info")
	_, ok = got.Value("authorization")
	assert.False(t, ok, "auth header values must not be exported on beholder.config.info")
}

// TestRecordConfigMetricSpan covers the trace emitted when the config metric is
// recorded: the span carries the same attributes as the gauge, so a record can
// be inspected from traces without querying the metric.
func TestRecordConfigMetricSpan(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MetricExportBatchSize = 2000

	tp := sdktrace.NewTracerProvider()
	sr := tracetest.NewSpanRecorder()
	tp.RegisterSpanProcessor(sr)
	mp := sdkmetric.NewMeterProvider()

	client := Client{Config: cfg, Meter: mp.Meter("test"), Tracer: tp.Tracer("test")}
	require.NoError(t, client.RecordConfigMetric(context.Background()))

	spans := sr.Ended()
	require.Len(t, spans, 1)
	span := spans[0]
	assert.Equal(t, "beholder.record_config", span.Name())
	assert.Equal(t, codes.Ok, span.Status().Code)

	// The span must carry exactly the attributes the gauge records, so a record
	// reads the same from traces as from the metric. The expectation is derived
	// from createConfigMetric, so an attribute added to the gauge without the
	// span (or the other way round) fails here instead of drifting silently.
	_, metricAttrs, err := createConfigMetric(mp.Meter("test"), cfg)
	require.NoError(t, err)
	got := attribute.NewSet(span.Attributes()...)
	want := attribute.NewSet(metricAttrs...)
	assert.True(t, got.Equals(&want),
		"span attributes must equal the beholder.config.info attributes\n span: %v\nmetric: %v",
		got.ToSlice(), want.ToSlice())

	v, ok := got.Value("metric_export_batch_size")
	require.True(t, ok, "metric_export_batch_size missing from the record span")
	assert.Equal(t, int64(2000), v.AsInt64())
}

// TestRecordConfigMetricWithoutTracer covers a zero-value client with no tracer:
// recording must succeed against a no-op tracer instead of panicking.
func TestRecordConfigMetricWithoutTracer(t *testing.T) {
	mp := sdkmetric.NewMeterProvider()
	client := Client{Config: DefaultConfig(), Meter: mp.Meter("test")}
	require.NoError(t, client.RecordConfigMetric(context.Background()))
}
