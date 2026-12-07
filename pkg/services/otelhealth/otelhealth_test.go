package otelhealth_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/smartcontractkit/chainlink-common/pkg/services"
	"github.com/smartcontractkit/chainlink-common/pkg/services/otelhealth"
)

// healthByService collects the exported health gauge, keyed by service_id.
func healthByService(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(t.Context(), &rm))
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "health" {
				continue
			}
			gauge, ok := m.Data.(metricdata.Gauge[int64])
			require.True(t, ok, "health must be an int64 gauge, got %T", m.Data)
			for _, dp := range gauge.DataPoints {
				id, ok := dp.Attributes.Value("service_id")
				require.True(t, ok)
				got[id.AsString()] = dp.Value
			}
		}
	}
	return got
}

func TestConfigureHooks_HealthStopsAfterDelete(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	var origSet, origDelete []string
	cfg, err := otelhealth.ConfigureHooks(services.HealthCheckerConfig{
		SetStatus: func(_ context.Context, name string, _ int) { origSet = append(origSet, name) },
		Delete:    func(_ context.Context, name string) { origDelete = append(origDelete, name) },
	}, provider.Meter("test"))
	require.NoError(t, err)

	ctx := t.Context()
	cfg.SetStatus(ctx, "kept", 1)
	cfg.SetStatus(ctx, "removed", 0)
	require.Equal(t, map[string]int64{"kept": 1, "removed": 0}, healthByService(t, reader))

	// The status changes with every check.
	cfg.SetStatus(ctx, "kept", 0)
	require.Equal(t, map[string]int64{"kept": 0, "removed": 0}, healthByService(t, reader))

	// A deleted service is not reported any more, in this and in every later collection.
	cfg.Delete(ctx, "removed")
	require.Equal(t, map[string]int64{"kept": 0}, healthByService(t, reader))
	require.Equal(t, map[string]int64{"kept": 0}, healthByService(t, reader))

	// A service that is registered again is reported again.
	cfg.SetStatus(ctx, "removed", 1)
	require.Equal(t, map[string]int64{"kept": 0, "removed": 1}, healthByService(t, reader))

	// The hooks that were configured before still run.
	require.Equal(t, []string{"kept", "removed", "kept", "removed"}, origSet)
	require.Equal(t, []string{"removed"}, origDelete)
}
