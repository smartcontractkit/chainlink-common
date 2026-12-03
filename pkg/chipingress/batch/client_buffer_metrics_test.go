package batch

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"google.golang.org/grpc"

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

// assertNoGaugePointWithAttr fails when a gauge carries a datapoint matching
// key=want. The metric itself may exist with other clients' datapoints: the
// registry is process-wide and tests elsewhere start clients without stopping
// them, so those clients stay observed under any later provider. Only the
// datapoint owned by this test is assertable.
func assertNoGaugePointWithAttr(t *testing.T, rm metricdata.ResourceMetrics, name, key, want string) {
	t.Helper()
	m, found := findMetric(rm, name)
	if !found {
		return
	}
	g, ok := m.Data.(metricdata.Gauge[int64])
	require.True(t, ok)
	for _, dp := range g.DataPoints {
		assert.False(t, hasStringAttr(dp.Attributes, key, want),
			"gauge %s must not carry a datapoint with %s=%s", name, key, want)
	}
}

// blockingPublish holds every publish until release closes, so queued
// messages pile up behind it and the buffer stays observably full.
func blockingPublish(release <-chan struct{}) func(context.Context, *chipingress.CloudEventBatch, ...grpc.CallOption) (*chipingress.PublishResponse, error) {
	return func(context.Context, *chipingress.CloudEventBatch, ...grpc.CallOption) (*chipingress.PublishResponse, error) {
		<-release
		return &chipingress.PublishResponse{}, nil
	}
}

// newRelease pairs a blockingPublish release channel with an idempotent
// closer. The cleanup unblocks a stalled publish so a failing assertion
// cannot hang the test inside Stop.
func newRelease(t *testing.T) (<-chan struct{}, func()) {
	t.Helper()
	release := make(chan struct{})
	var once sync.Once
	doRelease := func() { once.Do(func() { close(release) }) }
	t.Cleanup(doRelease)
	return release, doRelease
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

	t.Run("buffered_messages tracks a full buffer and returns to zero on drain", func(t *testing.T) {
		reader, restore := useTestMeterProvider(t)
		defer restore()

		release, doRelease := newRelease(t)
		mockClient := mocks.NewClient(t)
		mockClient.EXPECT().PublishBatch(mock.Anything, mock.Anything).
			RunAndReturn(blockingPublish(release)).Times(3)
		mockClient.EXPECT().Close().Return(nil).Maybe()

		// Batch size 1 with a single send slot: with 3 messages queued, one is
		// publishing, one sits in the blocked batcher, and the third stays in
		// the buffer — a stable full state to observe.
		client, err := NewBatchClient(mockClient,
			WithClientName(bufferMetricsTestClientName),
			WithMessageBuffer(10),
			WithBatchSize(1),
			WithMaxConcurrentSends(1),
			WithTransactionEnabled(true),
		)
		require.NoError(t, err)
		client.Start(t.Context())
		defer client.Stop()

		done := make(chan error, 3)
		cb := func(err error) { done <- err }
		for _, id := range []string{"e1", "e2", "e3"} {
			require.NoError(t, client.QueueMessage(bufferedBytesEvent(id, 64), cb))
		}
		require.Eventually(t, func() bool { return len(client.messageBuffer) == 1 },
			time.Second, 5*time.Millisecond, "settles with one message still buffered")

		rm := collectResourceMetrics(t, reader)
		msgs := mustInt64GaugePointWithAttr(t,
			mustInt64Gauge(t, rm, "chip_ingress.batch.buffered_messages"),
			"client_name", bufferMetricsTestClientName)
		assert.EqualValues(t, 1, msgs.Value, "gauge matches the buffer depth")
		buffered := mustInt64GaugePointWithAttr(t,
			mustInt64Gauge(t, rm, "chip_ingress.batch.buffered_bytes"),
			"client_name", bufferMetricsTestClientName)
		assert.Zero(t, buffered.Value, "no byte budget set: buffered_bytes is untracked (0)")

		doRelease()
		for range 3 {
			require.NoError(t, <-done)
		}

		rm = collectResourceMetrics(t, reader)
		msgs = mustInt64GaugePointWithAttr(t,
			mustInt64Gauge(t, rm, "chip_ingress.batch.buffered_messages"),
			"client_name", bufferMetricsTestClientName)
		assert.Zero(t, msgs.Value, "gauge returns to zero as the buffer drains")
	})

	t.Run("buffered_bytes tracks reserved bytes and returns to zero on drain", func(t *testing.T) {
		reader, restore := useTestMeterProvider(t)
		defer restore()

		release, doRelease := newRelease(t)
		mockClient := mocks.NewClient(t)
		mockClient.EXPECT().PublishBatch(mock.Anything, mock.Anything).
			RunAndReturn(blockingPublish(release)).Times(2)
		mockClient.EXPECT().Close().Return(nil).Maybe()

		client, err := NewBatchClient(mockClient,
			WithClientName(bufferMetricsTestClientName),
			WithMessageBuffer(10),
			WithBatchSize(1),
			WithMaxConcurrentSends(1),
			WithMaxBufferedBytes(1<<20),
			WithTransactionEnabled(true),
		)
		require.NoError(t, err)
		client.Start(t.Context())
		defer client.Stop()

		done := make(chan error, 2)
		cb := func(err error) { done <- err }
		require.NoError(t, client.QueueMessage(bufferedBytesEvent("e1", 256), cb))
		require.NoError(t, client.QueueMessage(bufferedBytesEvent("e2", 256), cb))
		// Both messages are out of the channel (one publishing, one in the
		// blocked batcher) but still reserve their bytes: reserved covers
		// in-flight messages, not just buffered ones.
		require.Eventually(t, func() bool { return len(client.messageBuffer) == 0 },
			time.Second, 5*time.Millisecond)

		rm := collectResourceMetrics(t, reader)
		buffered := mustInt64GaugePointWithAttr(t,
			mustInt64Gauge(t, rm, "chip_ingress.batch.buffered_bytes"),
			"client_name", bufferMetricsTestClientName)
		assert.Positive(t, buffered.Value, "reserved bytes cover in-flight messages")
		assert.Equal(t, client.BufferedBytes(), buffered.Value, "gauge matches BufferedBytes()")

		doRelease()
		for range 2 {
			require.NoError(t, <-done)
		}
		// Bytes are released after the callbacks return, so wait for the
		// budget to actually reach zero before collecting.
		require.Eventually(t, func() bool { return client.BufferedBytes() == 0 },
			time.Second, 5*time.Millisecond)

		rm = collectResourceMetrics(t, reader)
		buffered = mustInt64GaugePointWithAttr(t,
			mustInt64Gauge(t, rm, "chip_ingress.batch.buffered_bytes"),
			"client_name", bufferMetricsTestClientName)
		assert.Zero(t, buffered.Value, "gauge returns to zero as the buffer drains")
	})

	t.Run("an idle same-name client cannot hide a full buffer", func(t *testing.T) {
		reader, restore := useTestMeterProvider(t)
		defer restore()

		idleMock := mocks.NewClient(t)
		idleMock.EXPECT().Close().Return(nil).Maybe()
		idle, err := NewBatchClient(idleMock, WithClientName(bufferMetricsTestClientName))
		require.NoError(t, err)
		idle.Start(t.Context())
		defer idle.Stop()

		release, doRelease := newRelease(t)
		mockClient := mocks.NewClient(t)
		mockClient.EXPECT().PublishBatch(mock.Anything, mock.Anything).
			RunAndReturn(blockingPublish(release)).Times(4)
		mockClient.EXPECT().Close().Return(nil).Maybe()
		blocked, err := NewBatchClient(mockClient,
			WithClientName(bufferMetricsTestClientName), // same name on purpose
			WithMessageBuffer(10),
			WithBatchSize(1),
			WithMaxConcurrentSends(1),
			WithMaxBufferedBytes(1<<20),
			WithTransactionEnabled(true),
		)
		require.NoError(t, err)
		blocked.Start(t.Context())
		defer blocked.Stop()

		done := make(chan error, 4)
		cb := func(err error) { done <- err }
		for _, id := range []string{"e1", "e2", "e3", "e4"} {
			require.NoError(t, blocked.QueueMessage(bufferedBytesEvent(id, 64), cb))
		}
		require.Eventually(t, func() bool { return len(blocked.messageBuffer) == 2 },
			time.Second, 5*time.Millisecond)

		rm := collectResourceMetrics(t, reader)
		msgs := mustInt64GaugePointWithAttr(t,
			mustInt64Gauge(t, rm, "chip_ingress.batch.buffered_messages"),
			"client_name", bufferMetricsTestClientName)
		assert.EqualValues(t, 2, msgs.Value, "the idle client's 0 must not overwrite the full client's 2")
		buffered := mustInt64GaugePointWithAttr(t,
			mustInt64Gauge(t, rm, "chip_ingress.batch.buffered_bytes"),
			"client_name", bufferMetricsTestClientName)
		assert.Equal(t, blocked.BufferedBytes(), buffered.Value)

		doRelease()
		for range 4 {
			require.NoError(t, <-done)
		}
	})

	t.Run("a never-started client is not observed", func(t *testing.T) {
		reader, restore := useTestMeterProvider(t)
		defer restore()

		mockClient := mocks.NewClient(t)
		mockClient.EXPECT().Close().Return(nil).Maybe()

		client, err := NewBatchClient(mockClient,
			WithClientName("buffer_metrics_unstarted"),
			WithMessageBuffer(10),
		)
		require.NoError(t, err)
		for _, id := range []string{"e1", "e2", "e3"} {
			require.NoError(t, client.QueueMessage(bufferedBytesEvent(id, 64), nil))
		}

		// Registration happens on Start: a queued-but-never-started client is
		// neither observed nor retained by the meter.
		rm := collectResourceMetrics(t, reader)
		assertNoGaugePointWithAttr(t, rm, "chip_ingress.batch.buffered_messages", "client_name", "buffer_metrics_unstarted")
		assertNoGaugePointWithAttr(t, rm, "chip_ingress.batch.buffered_bytes", "client_name", "buffer_metrics_unstarted")
		client.Stop()
	})

	t.Run("config.info carries max_buffered_bytes", func(t *testing.T) {
		reader, restore := useTestMeterProvider(t)
		defer restore()

		// Both the set and unset (0) budget cases: the attribute is always
		// emitted so each client's series keeps a stable label set.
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

	t.Run("registering on a new provider does not disturb a still-collecting old one", func(t *testing.T) {
		prev := otel.GetMeterProvider()
		defer otel.SetMeterProvider(prev)

		// Provider A stays alive and collecting across the swap.
		readerA := sdkmetric.NewManualReader()
		providerA := sdkmetric.NewMeterProvider(sdkmetric.WithReader(readerA))
		defer func() { require.NoError(t, providerA.Shutdown(t.Context())) }()
		otel.SetMeterProvider(providerA)

		mockA := mocks.NewClient(t)
		mockA.EXPECT().PublishBatch(mock.Anything, mock.Anything).
			Return(&chipingress.PublishResponse{}, nil).Maybe()
		mockA.EXPECT().Close().Return(nil).Maybe()
		clientA, err := NewBatchClient(mockA,
			WithClientName("buffer_metrics_swap"),
			WithBatchSize(10),
			WithBatchInterval(time.Hour), // the batch never flushes: bytes stay reserved
			WithMaxBufferedBytes(1<<20),
		)
		require.NoError(t, err)
		clientA.Start(t.Context())
		defer clientA.Stop()
		require.NoError(t, clientA.QueueMessage(bufferedBytesEvent("e1", 256), nil))
		require.NoError(t, clientA.QueueMessage(bufferedBytesEvent("e2", 256), nil))
		require.Eventually(t, func() bool { return clientA.BufferedBytes() > 0 },
			time.Second, 5*time.Millisecond)

		// Swap in provider B while A still collects.
		readerB := sdkmetric.NewManualReader()
		providerB := sdkmetric.NewMeterProvider(sdkmetric.WithReader(readerB))
		defer func() { require.NoError(t, providerB.Shutdown(t.Context())) }()
		otel.SetMeterProvider(providerB)

		// Hammer A's reader while a client registers on B: A's callback must
		// keep observing A's own gauges, with no shared handles to race on.
		stopCollect := make(chan struct{})
		collectDone := make(chan struct{})
		go func() {
			defer close(collectDone)
			var rm metricdata.ResourceMetrics
			for {
				select {
				case <-stopCollect:
					return
				default:
					_ = readerA.Collect(context.Background(), &rm)
				}
			}
		}()

		mockB := mocks.NewClient(t)
		mockB.EXPECT().Close().Return(nil).Maybe()
		clientB, err := NewBatchClient(mockB, WithClientName("buffer_metrics_swap"))
		require.NoError(t, err)
		clientB.Start(t.Context())
		clientB.Stop()

		close(stopCollect)
		<-collectDone

		var rmA metricdata.ResourceMetrics
		require.NoError(t, readerA.Collect(t.Context(), &rmA))
		buffered := mustInt64GaugePointWithAttr(t,
			mustInt64Gauge(t, rmA, "chip_ingress.batch.buffered_bytes"),
			"client_name", "buffer_metrics_swap")
		assert.Equal(t, clientA.BufferedBytes(), buffered.Value,
			"the replaced provider keeps observing its own gauges")
	})

	t.Run("gauges are not observed after Stop", func(t *testing.T) {
		reader, restore := useTestMeterProvider(t)
		defer restore()

		mockClient := mocks.NewClient(t)
		mockClient.EXPECT().Close().Return(nil).Maybe()

		client, err := NewBatchClient(mockClient, WithClientName(bufferMetricsTestClientName))
		require.NoError(t, err)
		client.Start(t.Context())
		client.Stop()

		rm := collectResourceMetrics(t, reader)
		assertNoGaugePointWithAttr(t, rm, "chip_ingress.batch.buffered_messages", "client_name", bufferMetricsTestClientName)
		assertNoGaugePointWithAttr(t, rm, "chip_ingress.batch.buffered_bytes", "client_name", bufferMetricsTestClientName)
	})
}
