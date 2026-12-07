package otelhealth

import (
	"context"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/smartcontractkit/chainlink-common/pkg/services"
)

func NewChecker(ver, sha string, meter metric.Meter) (*services.HealthChecker, error) {
	cfg, err := ConfigureHooks(services.HealthCheckerConfig{Ver: ver, Sha: sha}, meter)
	if err != nil {
		return nil, err
	}
	return cfg.New(), nil
}

func ConfigureHooks(orig services.HealthCheckerConfig, meter metric.Meter) (services.HealthCheckerConfig, error) {
	cfg := orig // copy
	// The gauge is observable, and it reports the registered services only. A synchronous gauge
	// cannot drop a series: it would report the last status of an unregistered service until the
	// process stops.
	var (
		statusMu sync.RWMutex
		status   = map[string]int64{}
	)
	_, err := meter.Int64ObservableGauge("health", metric.WithDescription("Health status by service"),
		metric.WithInt64Callback(func(_ context.Context, o metric.Int64Observer) error {
			statusMu.RLock()
			defer statusMu.RUnlock()
			for name, value := range status {
				o.Observe(value, metric.WithAttributes(attribute.String("service_id", name)))
			}
			return nil
		}))
	if err != nil {
		return services.HealthCheckerConfig{}, err
	}
	version, err := meter.Int64Counter("version", metric.WithDescription("Version and SHA of the service"))
	if err != nil {
		return services.HealthCheckerConfig{}, err
	}
	uptimeSeconds, err := meter.Float64Counter("uptime_seconds", metric.WithDescription("Uptime of the service in seconds"))
	if err != nil {
		return services.HealthCheckerConfig{}, err
	}
	cfg.AddUptime = func(ctx context.Context, d time.Duration) {
		if orig.AddUptime != nil {
			orig.AddUptime(ctx, d)
		}
		uptimeSeconds.Add(ctx, d.Seconds())
	}
	cfg.IncVersion = func(ctx context.Context, ver string, sha string) {
		if orig.IncVersion != nil {
			orig.IncVersion(ctx, ver, sha)
		}
		version.Add(ctx, 1, metric.WithAttributes(attribute.String("version", ver), attribute.String("commit", sha)))
	}
	cfg.SetStatus = func(ctx context.Context, name string, value int) {
		if orig.SetStatus != nil {
			orig.SetStatus(ctx, name, value)
		}
		statusMu.Lock()
		status[name] = int64(value)
		statusMu.Unlock()
	}
	cfg.Delete = func(ctx context.Context, name string) {
		if orig.Delete != nil {
			orig.Delete(ctx, name)
		}
		statusMu.Lock()
		delete(status, name)
		statusMu.Unlock()
	}
	return cfg, nil
}
