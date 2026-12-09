package durableemitter

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/smartcontractkit/chainlink-common/pkg/chipingress"
	chipingressbatch "github.com/smartcontractkit/chainlink-common/pkg/chipingress/batch"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"
)

// globalEmitter holds the process-wide DurableEmitter instance, set by Setup.
var globalEmitter atomic.Pointer[DurableEmitter]

var (
	ErrNotInitialized = errors.New("durable emitter not initialized")
	ErrEmitFailed     = errors.New("durable emitter emit failed")
)

const defaultMaxBufferedBytes = 1024 * 1024 * 1024 // 1 GiB

// SetGlobalEmitter sets the global DurableEmitter.
func SetGlobalEmitter(d *DurableEmitter) {
	globalEmitter.Store(d)
}

// GetGlobalEmitter returns the global DurableEmitter, or nil if Setup has not been called.
func GetGlobalEmitter() *DurableEmitter {
	return globalEmitter.Load()
}

// GlobalEmit emits an event via the global DurableEmitter.
func GlobalEmit(ctx context.Context, body []byte, attrKVs ...any) error {
	d := globalEmitter.Load()
	if d == nil {
		return ErrNotInitialized
	}
	if err := d.Emit(ctx, body, attrKVs...); err != nil {
		return fmt.Errorf("%w: %w", ErrEmitFailed, err)
	}
	return nil
}

// GlobalEmitAsync emits an event via the global DurableEmitter without blocking
// the caller: the emit runs in a background goroutine and any error is ignored.
// It is a no-op when the emitter is not initialized. Use on hot paths where the
// real-time beholder emit already delivered the event and durability is
// best-effort.
func GlobalEmitAsync(ctx context.Context, body []byte, attrKVs ...any) {
	d := globalEmitter.Load()
	if d == nil {
		return
	}
	d.EmitAsync(ctx, body, attrKVs...)
}

// Delivery delivers a persisted event to its destination.
type Delivery interface {
	Emit(ctx context.Context, body []byte, attrKVs ...any) error
	Close() error
}

// SetupConfig holds all configuration required to create and start a
// DurableEmitter including its chip ingress transport clients.
type SetupConfig struct {
	// Endpoint is the gRPC address for the Chip Ingress service.
	Endpoint string
	// InsecureConnection disables TLS when true.
	InsecureConnection bool
	// Auth configures chip ingress credentials. AuthKeySigner may be nil at init
	// for LOOP plugins; call SetGlobalSigner after the CSA keystore is available.
	Auth AuthConfig
	// RetransmitEnabled controls whether the retransmit and cleanup loops run.
	// Set to true for the host (chainlink node) process.
	// Set to false for LOOP plugin processes — the host's retransmit loop picks
	// up any rows inserted by plugin-side DurableEmitters from the shared DB.
	RetransmitEnabled bool

	// Batch client tuning — zero values use package defaults.
	BatchSize          int           // default: 50
	BatchInterval      time.Duration // default: 50ms
	MaxConcurrentSends int           // default: 4
	MaxPublishTimeout  time.Duration // default: 5s
	ShutdownTimeout    time.Duration // default: 30s
	// MessageBufferSize is the capacity of the batch client's producer→batcher
	// channel. QueueMessage drops events (non-blocking send) when this is full,
	// which happens when emit throughput outpaces the batcher.
	MessageBufferSize int // default: 10000
	// MaxBufferedBytes caps the total proto size of messages the batch client
	// has accepted but not yet sent; over-budget emits are rejected with
	// chipingressbatch.ErrBufferedBytesExceeded.
	MaxBufferedBytes int64 // default: 1GB

	Delivery Delivery

	// EmitterConfig overrides DefaultConfig when non-nil.
	EmitterConfig *Config
	// Meter is the OpenTelemetry meter for instrumentation. Nil disables metrics.
	Meter metric.Meter
	// TracerProvider is used for the emitter's spans and the chip ingress gRPC
	// client spans. Nil uses the global otel tracer provider.
	TracerProvider trace.TracerProvider
}

// Setup creates a DurableEmitter with a dedicated batch chip ingress client,
// registers it as the global emitter, and returns it unconfigured.
func Setup(
	store DurableEventStore,
	cfg SetupConfig,
	lggr logger.Logger,
) (*DurableEmitter, error) {
	if cfg.Endpoint == "" && cfg.Delivery == nil {
		return nil, errors.New("chip ingress endpoint is required for DurableEmitter")
	}
	if store == nil {
		return nil, errors.New("durable event store is required for DurableEmitter")
	}
	if lggr == nil {
		return nil, errors.New("logger is required for DurableEmitter")
	}

	var deliveryEmitter BatchEmitter
	if cfg.Delivery != nil {
		deliveryEmitter = newDeliveryBatchEmitter(cfg.Delivery, cfg)
	}

	var chipEmitter BatchEmitter
	if cfg.Endpoint != "" {
		auth, err := NewAuthHeaderProvider(cfg.Auth)
		if err != nil {
			return nil, fmt.Errorf("failed to build chip ingress auth: %w", err)
		}

		chipOpts := buildChipOpts(cfg, auth)

		batchChipClient, err := chipingress.NewClient(cfg.Endpoint, chipOpts...)
		if err != nil {
			return nil, fmt.Errorf("failed to create batch chip ingress client: %w", err)
		}

		batchClient, err := chipingressbatch.NewBatchClient(batchChipClient,
			chipingressbatch.WithBatchSize(defaultInt(cfg.BatchSize, 50)),
			chipingressbatch.WithBatchInterval(defaultDuration(cfg.BatchInterval, 50*time.Millisecond)),
			chipingressbatch.WithMaxConcurrentSends(defaultInt(cfg.MaxConcurrentSends, 4)),
			chipingressbatch.WithMessageBuffer(defaultInt(cfg.MessageBufferSize, 10_000)),
			chipingressbatch.WithMaxBufferedBytes(defaultInt64(cfg.MaxBufferedBytes, defaultMaxBufferedBytes)),
			chipingressbatch.WithMaxPublishTimeout(defaultDuration(cfg.MaxPublishTimeout, 5*time.Second)),
			chipingressbatch.WithShutdownTimeout(defaultDuration(cfg.ShutdownTimeout, 30*time.Second)),
			chipingressbatch.WithClientName(chipingressbatch.ClientNameDurableEmitter),
		)
		if err != nil {
			_ = batchChipClient.Close()
			return nil, fmt.Errorf("failed to create batch client: %w", err)
		}
		chipEmitter = batchClient
	}

	var batchEmitter BatchEmitter
	switch {
	case deliveryEmitter != nil && chipEmitter != nil:
		batchEmitter = newRoutedBatchEmitter(deliveryEmitter, chipEmitter)
	case deliveryEmitter != nil:
		batchEmitter = deliveryEmitter
	case chipEmitter != nil:
		batchEmitter = chipEmitter
	default:
		return nil, errors.New("durable emitter requires a delivery or chip ingress endpoint")
	}

	emitterCfg := DefaultConfig()
	if cfg.EmitterConfig != nil {
		emitterCfg = *cfg.EmitterConfig
	}
	if emitterCfg.TracerProvider == nil {
		emitterCfg.TracerProvider = cfg.TracerProvider
	}

	emitter, err := NewDurableEmitter(store, batchEmitter, cfg.RetransmitEnabled, emitterCfg, lggr, cfg.Meter)
	if err != nil {
		batchEmitter.Stop()
		return nil, fmt.Errorf("failed to create durable emitter: %w", err)
	}

	SetGlobalEmitter(emitter)

	lggr.Infow("DurableEmitter created — call Start() or register with service lifecycle",
		"endpoint", cfg.Endpoint,
		"retransmitEnabled", cfg.RetransmitEnabled,
	)
	return emitter, nil
}

func buildChipOpts(cfg SetupConfig, auth chipingress.HeaderProvider) []chipingress.Opt {
	opts := []chipingress.Opt{chipingress.WithClientName(chipingressbatch.ClientNameDurableEmitter)}
	if cfg.InsecureConnection {
		opts = append(opts, chipingress.WithInsecureConnection())
	} else {
		opts = append(opts, chipingress.WithTLS())
	}
	if auth != nil {
		opts = append(opts, chipingress.WithTokenAuth(auth))
	}
	if cfg.TracerProvider != nil {
		opts = append(opts, chipingress.WithTracerProvider(cfg.TracerProvider))
	}
	return opts
}

func defaultInt(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

func defaultInt64(v, def int64) int64 {
	if v <= 0 {
		return def
	}
	return v
}

func defaultDuration(v, def time.Duration) time.Duration {
	if v <= 0 {
		return def
	}
	return v
}
