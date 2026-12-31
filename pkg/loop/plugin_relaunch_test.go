package loop_test

import (
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/smartcontractkit/chainlink-common/pkg/logger"
	"github.com/smartcontractkit/chainlink-common/pkg/loop"
	"github.com/smartcontractkit/chainlink-common/pkg/loop/internal/goplugin"
	"github.com/smartcontractkit/chainlink-common/pkg/services/servicetest"
)

// relaunchCount reads the relaunch counter of the plugin service named service.
func relaunchCount(t *testing.T, reader *sdkmetric.ManualReader, service string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(t.Context(), &rm))
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			require.True(t, ok, "the relaunch counter must be an int64 sum, got %T", m.Data)
			for _, dp := range sum.DataPoints {
				got, _ := dp.Attributes.Value(attribute.Key("service"))
				require.Equal(t, service, got.AsString())
				plugin, _ := dp.Attributes.Value(attribute.Key("plugin"))
				require.Equal(t, loop.PluginStandardCapabilitiesName, plugin.AsString())
				total += dp.Value
			}
		}
	}
	return total
}

func TestPluginService_CountsRelaunches(t *testing.T) {
	t.Parallel()

	t.Run("every relaunch of a plugin that was killed is counted, and the first launch is not", func(t *testing.T) {
		t.Parallel()
		reader := sdkmetric.NewManualReader()
		counter, err := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test").Int64Counter("relaunches")
		require.NoError(t, err)

		svc := loop.NewStandardCapabilitiesService(logger.Test(t), loop.GRPCOpts{}, func() *exec.Cmd {
			return NewHelperProcessCommand(loop.PluginStandardCapabilitiesName, false, 0)
		})
		hook := svc.XXXTestHook()
		servicetest.Run(t, svc)
		hook.CountRelaunchesWith(counter)
		require.NoError(t, svc.WaitCtx(t.Context()))
		require.Zero(t, relaunchCount(t, reader, svc.Name()), "the first launch is not a relaunch")

		for want := int64(1); want <= 2; want++ {
			hook.Kill()
			require.Eventually(t, func() bool { return relaunchCount(t, reader, svc.Name()) == want },
				3*goplugin.KeepAliveTickDuration, 100*time.Millisecond, "relaunch %d must be counted", want)
			require.Eventually(t, func() bool { return svc.Ready() == nil },
				3*goplugin.KeepAliveTickDuration, 100*time.Millisecond, "the plugin must answer again")
		}
		// A plugin that runs is not launched again.
		require.Never(t, func() bool { return relaunchCount(t, reader, svc.Name()) > 2 },
			2*goplugin.KeepAliveTickDuration, 500*time.Millisecond)
	})

	t.Run("a plugin that was never launched is not counted", func(t *testing.T) {
		t.Parallel()
		reader := sdkmetric.NewManualReader()
		counter, err := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test").Int64Counter("relaunches")
		require.NoError(t, err)

		svc := loop.NewStandardCapabilitiesService(logger.Test(t), loop.GRPCOpts{}, func() *exec.Cmd {
			return exec.Command("not/found/path/to/binary")
		})
		hook := svc.XXXTestHook()
		servicetest.Run(t, svc)
		hook.CountRelaunchesWith(counter)
		// The launch is tried again at every tick and fails every time.
		require.Never(t, func() bool { return relaunchCount(t, reader, svc.Name()) > 0 },
			2*goplugin.KeepAliveTickDuration+time.Second, 500*time.Millisecond)
	})
}
