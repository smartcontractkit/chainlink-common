package batch

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/smartcontractkit/chainlink-common/pkg/chipingress"
	"github.com/smartcontractkit/chainlink-common/pkg/chipingress/mocks"
)

const bufferMetricsTestClientName = "buffer_metrics_test"

func mustInt64Gauge(t *testing.T, rm metricdata.ResourceMetrics, name string) metricdata.Gauge[int64] {
	t.Helper()
	g, ok := mustMetric(t, rm, name).Data.(metricdata.Gauge[int64])
	require.True(t, ok)
	return g
}

func mustInt64GaugePointWithAttr(t *testing.T, g metricdata.Gauge[int64], key, want string) metricdata.DataPoint[int64] {
	t.Helper()
	for _, dp := range g.DataPoints {
		if hasStringAttr(dp.Attributes, key, want) {
			return dp
		}
	}
	t.Fatalf("gauge datapoint with %s=%s not found", key, want)
	return metricdata.DataPoint[int64]{}
}

func findMetric(rm metricdata.ResourceMetrics, name string) (metricdata.Metrics, bool) {
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == name {
				return m, true
			}
		}
	}
	return metricdata.Metrics{}, false
}

func TestBatchClient_BufferPressureGauges(t *testing.T) {
	t.Run("read zero with no traffic", func(t *testing.T) {
		reader, restore := useTestMeterProvider(t)
		defer restore()

		mockClient := mocks.NewClient(t)
		mockClient.EXPECT().Close().Return(nil).Maybe()

		client, err := NewBatchClient(mockClient, WithClientName(bufferMetricsTestClientName))
		require.NoError(t, err)
		client.Start(t.Context())
		defer client.Stop()

		rm := collectResourceMetrics(t, reader)
		msgs := mustInt64GaugePointWithAttr(t,
			mustInt64Gauge(t, rm, "chip_ingress.batch.buffered_messages"),
			"client_name", bufferMetricsTestClientName)
		assert.Zero(t, msgs.Value)
		buffered := mustInt64GaugePointWithAttr(t,
			mustInt64Gauge(t, rm, "chip_ingress.batch.buffered_bytes"),
			"client_name", bufferMetricsTestClientName)
		assert.Zero(t, buffered.Value)
	})

	t.Run("buffered_messages tracks queued messages and returns to zero on drain", func(t *testing.T) {
		reader, restore := useTestMeterProvider(t)
		defer restore()

		mockClient := mocks.NewClient(t)
		mockClient.EXPECT().PublishBatch(mock.Anything, mock.Anything).
			Return(&chipingress.PublishResponse{}, nil).Times(3)
		mockClient.EXPECT().Close().Return(nil).Maybe()

		client, err := NewBatchClient(mockClient,
			WithClientName(bufferMetricsTestClientName),
			WithMessageBuffer(10),
			WithBatchSize(1),
			WithTransactionEnabled(true),
		)
		require.NoError(t, err)

		// Messages queued before Start sit in the buffer: pressure is visible pre-start.
		done := make(chan error, 3)
		cb := func(err error) { done <- err }
		for _, id := range []string{"e1", "e2", "e3"} {
			require.NoError(t, client.QueueMessage(bufferedBytesEvent(id, 64), cb))
		}

		rm := collectResourceMetrics(t, reader)
		msgs := mustInt64GaugePointWithAttr(t,
			mustInt64Gauge(t, rm, "chip_ingress.batch.buffered_messages"),
			"client_name", bufferMetricsTestClientName)
		assert.EqualValues(t, 3, msgs.Value)
		buffered := mustInt64GaugePointWithAttr(t,
			mustInt64Gauge(t, rm, "chip_ingress.batch.buffered_bytes"),
			"client_name", bufferMetricsTestClientName)
		assert.Zero(t, buffered.Value, "no byte budget set: buffered_bytes stays 0")

		client.Start(t.Context())
		for range 3 {
			require.NoError(t, <-done)
		}

		rm = collectResourceMetrics(t, reader)
		msgs = mustInt64GaugePointWithAttr(t,
			mustInt64Gauge(t, rm, "chip_ingress.batch.buffered_messages"),
			"client_name", bufferMetricsTestClientName)
		assert.Zero(t, msgs.Value, "gauge returns to zero as the buffer drains")
		client.Stop()
	})

	t.Run("buffered_bytes tracks reserved bytes and returns to zero on drain", func(t *testing.T) {
		reader, restore := useTestMeterProvider(t)
		defer restore()

		mockClient := mocks.NewClient(t)
		mockClient.EXPECT().PublishBatch(mock.Anything, mock.Anything).
			Return(&chipingress.PublishResponse{}, nil).Once()
		mockClient.EXPECT().Close().Return(nil).Maybe()

		client, err := NewBatchClient(mockClient,
			WithClientName(bufferMetricsTestClientName),
			WithMessageBuffer(10),
			WithBatchSize(2),
			WithBatchInterval(time.Hour), // flush only at batch size: exactly one publish
			WithMaxBufferedBytes(1<<20),
			WithTransactionEnabled(true),
		)
		require.NoError(t, err)

		done := make(chan error, 2)
		cb := func(err error) { done <- err }
		require.NoError(t, client.QueueMessage(bufferedBytesEvent("e1", 256), cb))
		require.NoError(t, client.QueueMessage(bufferedBytesEvent("e2", 256), cb))

		rm := collectResourceMetrics(t, reader)
		buffered := mustInt64GaugePointWithAttr(t,
			mustInt64Gauge(t, rm, "chip_ingress.batch.buffered_bytes"),
			"client_name", bufferMetricsTestClientName)
		assert.Positive(t, buffered.Value)
		assert.Equal(t, client.BufferedBytes(), buffered.Value, "gauge matches BufferedBytes()")

		client.Start(t.Context())
		for range 2 {
			require.NoError(t, <-done)
		}

		rm = collectResourceMetrics(t, reader)
		buffered = mustInt64GaugePointWithAttr(t,
			mustInt64Gauge(t, rm, "chip_ingress.batch.buffered_bytes"),
			"client_name", bufferMetricsTestClientName)
		assert.Zero(t, buffered.Value, "gauge returns to zero as the buffer drains")
		client.Stop()
	})

	t.Run("config.info carries max_buffered_bytes", func(t *testing.T) {
		reader, restore := useTestMeterProvider(t)
		defer restore()

		// Both the set and unset (0) budget cases: the attribute is always emitted
		// so each client's series keeps a stable label set.
		for _, tc := range []struct {
			budget int64
			name   string
		}{{4096, "buffer_metrics_test_set"}, {0, "buffer_metrics_test_unset"}} {
			mockClient := mocks.NewClient(t)
			mockClient.EXPECT().Close().Return(nil).Maybe()

			client, err := NewBatchClient(mockClient,
				WithClientName(tc.name),
				WithMaxBufferedBytes(tc.budget),
			)
			require.NoError(t, err)
			client.metrics.recordConfig(t.Context(), client)
			client.Stop()

			rm := collectResourceMetrics(t, reader)
			cfg := mustInt64Gauge(t, rm, "chip_ingress.batch.config.info")
			dp := mustInt64GaugePointWithAttr(t, cfg, "client_name", tc.name)
			assert.True(t, hasIntAttr(dp.Attributes, "max_buffered_bytes", int(tc.budget)))
		}
	})

	t.Run("gauges are unregistered on Stop", func(t *testing.T) {
		reader, restore := useTestMeterProvider(t)
		defer restore()

		mockClient := mocks.NewClient(t)
		mockClient.EXPECT().Close().Return(nil).Maybe()

		client, err := NewBatchClient(mockClient, WithClientName(bufferMetricsTestClientName))
		require.NoError(t, err)
		client.Stop()

		rm := collectResourceMetrics(t, reader)
		_, found := findMetric(rm, "chip_ingress.batch.buffered_messages")
		assert.False(t, found, "buffered_messages must not be observed after Stop")
		_, found = findMetric(rm, "chip_ingress.batch.buffered_bytes")
		assert.False(t, found, "buffered_bytes must not be observed after Stop")
	})
}
