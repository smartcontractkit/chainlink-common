package beholder

import (
	"context"
	"errors"
	"fmt"
	"io"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	otellog "go.opentelemetry.io/otel/log"
	otelmetric "go.opentelemetry.io/otel/metric"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdkresource "go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	oteltrace "go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/smartcontractkit/chainlink-common/pkg/chipingress"
	pkglogger "github.com/smartcontractkit/chainlink-common/pkg/logger"
	"github.com/smartcontractkit/chainlink-common/pkg/services"
)

const defaultGRPCCompressor = "gzip"

type Emitter interface {
	// Sends message with bytes and attributes to OTel Collector
	Emit(ctx context.Context, body []byte, attrKVs ...any) error
	io.Closer
}

type Client struct {
	services.Service
	eng *services.Engine

	Config Config
	// Logger
	Logger otellog.Logger
	// Tracer
	Tracer oteltrace.Tracer
	// Meter
	Meter otelmetric.Meter
	// Message Emitter
	Emitter Emitter
	// Chip
	Chip chipingress.Client

	// domainEmitters are built when Config.ChipDomainEmittersEnabled is set and retrieved with ForDomain.
	domainEmitters map[Domain]*domainEmitter

	// Providers
	LoggerProvider        otellog.LoggerProvider
	TracerProvider        oteltrace.TracerProvider
	MeterProvider         otelmetric.MeterProvider
	MessageLoggerProvider otellog.LoggerProvider

	// lazySigner allows updating the keystore after client initialization.
	lazySigner *lazySigner

	// OnClose
	OnClose func() error
}

// initService wires up the services.Service lifecycle for the Client.
// Must be called exactly once after populating the Client fields.
func (c *Client) initService(lggr pkglogger.Logger, batchSvc *ChipIngressBatchEmitterService) {
	c.Service, c.eng = services.Config{
		Name:  "BeholderClient",
		Close: c.close,
		NewSubServices: func(l pkglogger.Logger) []services.Service {
			var subs []services.Service
			if batchSvc != nil {
				subs = append(subs, batchSvc)
			}
			for _, domain := range allDomains() {
				if em, ok := c.domainEmitters[domain]; ok {
					subs = append(subs, em.ChipIngressBatchEmitterService)
				}
			}
			return subs
		},
	}.NewServiceEngine(lggr)
}

// NewClient creates a new Client with initialized OpenTelemetry components
// To handle OpenTelemetry errors use [otel.SetErrorHandler](https://pkg.go.dev/go.opentelemetry.io/otel#SetErrorHandler) with [NewOtelErrorHandler]
func NewClient(cfg Config) (*Client, error) {
	if cfg.OtelExporterGRPCEndpoint != "" && cfg.OtelExporterHTTPEndpoint != "" {
		return nil, errors.New("only one exporter endpoint should be set")
	}
	if cfg.OtelExporterGRPCEndpoint == "" && cfg.OtelExporterHTTPEndpoint == "" {
		return nil, errors.New("at least one exporter endpoint should be set")
	}
	if cfg.OtelExporterHTTPEndpoint != "" {
		factory := func(options ...otlploghttp.Option) (sdklog.Exporter, error) {
			// note: context is unused internally
			return otlploghttp.New(context.Background(), options...) //nolint
		}
		return NewHTTPClient(cfg, factory)
	}

	factory := func(options ...otlploggrpc.Option) (sdklog.Exporter, error) {
		// note: context is unused internally
		return otlploggrpc.New(context.Background(), options...) //nolint
	}

	return NewGRPCClient(cfg, factory)
}

// Used for testing to override the default exporter
type otlploggrpcFactory func(options ...otlploggrpc.Option) (sdklog.Exporter, error)

// NewGRPCClient creates a GRPC based beholder Client. Use NewClient to create a client from a Config which will pick
// the best client type from the Config.
func NewGRPCClient(cfg Config, otlploggrpcNew otlploggrpcFactory) (_ *Client, err error) {
	chipIngressEnabled := cfg.ChipIngressEmitterEnabled || cfg.ChipIngressEmitterGRPCEndpoint != ""
	if cfg.ChipDomainEmittersEnabled && !chipIngressEnabled {
		return nil, errors.New("ChipDomainEmittersEnabled requires chip ingress (ChipIngressEmitterGRPCEndpoint)")
	}
	// Domain emitters are always batch emitters; like the batch emitter, they need a real logger.
	if cfg.ChipDomainEmittersEnabled && cfg.ChipIngressLogger == nil {
		return nil, errors.New("ChipIngressLogger is required when ChipDomainEmittersEnabled is true")
	}

	baseResource, err := newOtelResource(cfg)
	if err != nil {
		return nil, err
	}
	creds := insecure.NewCredentials()
	if !cfg.InsecureConnection && cfg.CACertFile != "" {
		creds, err = credentials.NewClientTLSFromFile(cfg.CACertFile, "")
		if err != nil {
			return nil, err
		}
	}

	// Initialize auth here for reuse with log, trace, and metric exporters
	// Two modes are supported:
	// 1. Static auth: If AuthHeadersTTL == 0, use AuthHeaders as-is and never change
	// 2. Rotating auth: If AuthHeadersTTL > 0, create lazySigner for deferred keystore injection
	auth, signer, err := buildRotatingAuth(cfg)
	if err != nil {
		return nil, err
	}

	traceStatsHandler := newExportStatsHandler(signalTraces, cfg.AuthPublicKeyHex)

	// Tracer
	tracerProvider, meteredTraces, err := newTracerProvider(cfg, baseResource, auth, creds, traceStatsHandler)
	if err != nil {
		return nil, err
	}
	// If any later step fails, shut the providers down so their gRPC
	// connections and the metric periodic-reader goroutine are not leaked.
	defer func() {
		if err != nil {
			_ = tracerProvider.Shutdown(context.Background())
		}
	}()
	tracer := tracerProvider.Tracer(defaultPackageName)

	logStatsHandler := newExportStatsHandler(signalLogs, cfg.AuthPublicKeyHex)
	metricStatsHandler := newExportStatsHandler(signalMetrics, cfg.AuthPublicKeyHex)

	// Meter
	meterProvider, meteredMetrics, err := newMeterProvider(cfg, baseResource, auth, creds, metricStatsHandler)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = meterProvider.Shutdown(context.Background())
		}
	}()
	meter := meterProvider.Meter(defaultPackageName)

	// Shared export instruments beholder.export.* metrics
	expMetrics, err := newExportMetrics(meter)
	if err != nil {
		return nil, err
	}
	logStatsHandler.attachMetrics(expMetrics)
	metricStatsHandler.attachMetrics(expMetrics)
	traceStatsHandler.attachMetrics(expMetrics)
	meteredMetrics.attachMetrics(expMetrics, cfg.AuthPublicKeyHex)
	meteredTraces.attachMetrics(expMetrics, cfg.AuthPublicKeyHex)

	// Shared log exporter for both logger and message emitter.
	logOpts, err := newLoggerOpts(cfg, auth, creds, logStatsHandler)
	if err != nil {
		return nil, err
	}
	rawLogExporter, err := otlploggrpcNew(logOpts...)
	if err != nil {
		return nil, err
	}
	sharedLogExporter := newMeteredLogExporter(rawLogExporter, expMetrics, cfg.AuthPublicKeyHex)

	// Logger
	var loggerProvider *sdklog.LoggerProvider
	if !cfg.LogStreamingEnabled {
		loggerProvider = BeholderNoopLoggerProvider()
	} else {
		loggerOpts, err := newLoggerProviderOpts(cfg, baseResource, sharedLogExporter)
		if err != nil {
			return nil, err
		}
		loggerProvider = sdklog.NewLoggerProvider(loggerOpts...)
	}
	defer func() {
		if err != nil {
			_ = loggerProvider.Shutdown(context.Background())
		}
	}()
	logger := loggerProvider.Logger(defaultPackageName)

	// Message emitter
	messageLoggerOpts, err := newMessageLoggerProviderOpts(cfg, baseResource, sharedLogExporter)
	if err != nil {
		return nil, err
	}
	messageLoggerProvider := sdklog.NewLoggerProvider(messageLoggerOpts...)
	defer func() {
		if err != nil {
			_ = messageLoggerProvider.Shutdown(context.Background())
		}
	}()
	messageLogger := messageLoggerProvider.Logger(defaultPackageName)

	// Use the messageEmitter by default
	// This will eventually be removed in favor of chip-ingress emitter
	// and logs will be sent via OTLP using the regular Logger instead of calling Emit
	emitter := NewMessageEmitter(messageLogger)
	var batchEmitterService *ChipIngressBatchEmitterService
	var domainEmitters map[Domain]*domainEmitter
	var chipIngressClient chipingress.Client = &chipingress.NoopClient{}
	lggr := cfg.ChipIngressLogger
	if lggr == nil {
		lggr = pkglogger.Nop()
	}
	// if chip ingress is enabled, create dual source emitter that sends to both otel collector and chip ingress
	// eventually we will remove the dual source emitter and just use chip ingress
	if chipIngressEnabled {
		var opts []chipingress.Opt
		resourceAttrs := resourceAttributesToStringMap(cfg.ResourceAttributes)

		if cfg.ChipIngressInsecureConnection {
			opts = append(opts, chipingress.WithInsecureConnection())
		} else {
			opts = append(opts, chipingress.WithTLS())
		}
		// Chip ingress auth
		switch {
		// Rotating auth
		case auth != nil:
			opts = append(opts, chipingress.WithTokenAuth(auth))
		// Static auth
		case len(cfg.AuthHeaders) > 0:
			opts = append(opts, chipingress.WithTokenAuth(
				NewStaticAuth(cfg.AuthHeaders, !cfg.ChipIngressInsecureConnection),
			))
		// No auth
		default:
		}

		// Set OpenTelemetry providers
		opts = append(opts, chipingress.WithMeterProvider(meterProvider))
		opts = append(opts, chipingress.WithTracerProvider(tracerProvider))

		// Domain emitters share everything above and set their own header provider.
		if cfg.ChipDomainEmittersEnabled {
			domainEmitters, err = newDomainEmitters(cfg, opts, resourceAttrs, lggr)
			if err != nil {
				return nil, err
			}
			defer func() {
				if err != nil {
					for _, em := range domainEmitters {
						_ = em.chipClient.Close()
					}
				}
			}()
		}

		if len(resourceAttrs) > 0 {
			opts = append(opts, chipingress.WithResourceAttributeHeaders(resourceAttrs))
		}

		chipIngressClient, err = chipingress.NewClient(cfg.ChipIngressEmitterGRPCEndpoint, opts...)
		if err != nil {
			return nil, err
		}
		defer func() {
			if err != nil {
				_ = chipIngressClient.Close()
			}
		}()

		var chipIngressEmitter Emitter
		if cfg.ChipIngressBatchEmitterEnabled {
			if cfg.ChipIngressLogger == nil {
				return nil, errors.New("ChipIngressLogger is required when ChipIngressBatchEmitterEnabled is true")
			}
			batchEmitterService, err = NewChipIngressBatchEmitterService(chipIngressClient, cfg, cfg.ChipIngressLogger)
			if err != nil {
				return nil, fmt.Errorf("failed to create chip ingress batch emitter: %w", err)
			}
			// Batch emitter lifecycle is owned by Client's service-engine sub-service wiring.
			// Wrap it with noCloseEmitter so DualSourceEmitter.Close() does not attempt to
			// close it directly; the service engine closes batchEmitterService in sub-service
			// teardown after parent close hook completes.
			chipIngressEmitter = noCloseEmitter{Emitter: batchEmitterService}
		} else {
			chipIngressEmitter, err = ChipIngressEmitterConfig{Lggr: lggr}.New(chipIngressClient)
			if err != nil {
				return nil, fmt.Errorf("failed to create chip ingress emitter: %w", err)
			}
		}

		emitter, err = DualSourceEmitterConfig{Lggr: lggr}.New(chipIngressEmitter, emitter)
		if err != nil {
			return nil, fmt.Errorf("failed to create dual source emitter: %w", err)
		}
	}

	onClose := func() (err error) {
		for _, provider := range []shutdowner{messageLoggerProvider, loggerProvider, tracerProvider, meterProvider} {
			err = errors.Join(err, provider.Shutdown(context.Background()))
		}
		return
	}
	c := &Client{
		Config:                cfg,
		Logger:                logger,
		Tracer:                tracer,
		Meter:                 meter,
		Emitter:               emitter,
		Chip:                  chipIngressClient,
		domainEmitters:        domainEmitters,
		LoggerProvider:        loggerProvider,
		TracerProvider:        tracerProvider,
		MeterProvider:         meterProvider,
		MessageLoggerProvider: messageLoggerProvider,
		lazySigner:            signer,
		OnClose:               onClose,
	}
	c.initService(lggr, batchEmitterService)
	return c, nil
}

// close is the lifecycle Close hook: OTel/message shutdown and CHIP close.
// The chip ingress emitters (default and domain) are closed by the service engine's
// sub-service teardown after this hook.
// shortcut: they drain after the providers are shut down, so drain-time telemetry is not exported.
func (c *Client) close() (err error) {
	if c.Emitter != nil {
		err = errors.Join(err, c.Emitter.Close())
	}
	if c.OnClose != nil {
		err = errors.Join(err, c.OnClose())
	}
	return err
}

// noCloseEmitter delegates Emit to the wrapped emitter but makes Close a no-op.
// Use this when lifecycle ownership is external (e.g. service engine sub-service).
type noCloseEmitter struct{ Emitter }

func (n noCloseEmitter) Close() error { return nil }

// Returns a new Client with the same configuration but with a different package name
// Deprecated: Use ForName
//
//go:fix inline
func (c Client) ForPackage(name string) Client {
	return c.ForName(name)
}

// ForName returns a new Client with the same configuration but with a different name.
// For global package-scoped telemetry, use the package name.
// For injected component-scoped telemetry, use a fully qualified name that uniquely identifies this instance.
func (c Client) ForName(name string) Client {
	// Logger
	logger := c.LoggerProvider.Logger(name)
	// Tracer
	tracer := c.TracerProvider.Tracer(name)
	// Meter
	meter := c.MeterProvider.Meter(name)
	// Message Emitter
	messageLogger := c.MessageLoggerProvider.Logger(name)
	messageEmitter := &messageEmitter{messageLogger: messageLogger}

	newClient := c // copy
	newClient.Logger = logger
	newClient.Tracer = tracer
	newClient.Meter = meter
	newClient.Emitter = messageEmitter
	return newClient
}

// SetSigner updates the signer in the lazy signer.
// This method enables setting the signer after the beholder client has been created, which is useful
// when the signer is not available at client initialization time but the client needs to be configured
// with rotating auth. The underlying lazy signer is thread-safe.
func (c *Client) SetSigner(signer Signer) {
	if c.lazySigner != nil {
		c.lazySigner.Set(signer)
	}
}

// IsSignerSet returns true if a signer has been set in the lazy signer.
func (c *Client) IsSignerSet() bool {
	return c.lazySigner != nil && c.lazySigner.IsSet()
}

func newOtelResource(cfg Config) (resource *sdkresource.Resource, err error) {
	extraResources, err := sdkresource.New(
		context.Background(),
		sdkresource.WithOS(),
		sdkresource.WithContainer(),
		sdkresource.WithHost(),
	)
	if err != nil {
		return nil, err
	}
	resource, err = sdkresource.Merge(
		sdkresource.Default(),
		extraResources,
	)
	if err != nil {
		return nil, err
	}

	// Add csa public key resource attribute
	csaPublicKeyHex := csaPublicKeyNotConfigured
	if len(cfg.AuthPublicKeyHex) > 0 {
		csaPublicKeyHex = cfg.AuthPublicKeyHex
	}
	csaPublicKeyAttr := attribute.String("csa_public_key", csaPublicKeyHex)
	resource, err = sdkresource.Merge(
		sdkresource.NewSchemaless(csaPublicKeyAttr),
		resource,
	)
	if err != nil {
		return nil, err
	}

	// Add custom resource attributes last so they override detected and default values.
	resource, err = sdkresource.Merge(
		resource,
		sdkresource.NewSchemaless(cfg.ResourceAttributes...),
	)
	if err != nil {
		return nil, err
	}
	return
}

// RecordConfigMetric records the beholder config as a metric.
//
// It is meant to be called on a long interval (chainlink core uses one hour;
// see core/services/beholder/config_recorder.go). The OTel SDK keeps reporting
// the last recorded gauge value on every collection, so the series stays
// current without re-recording, and recording more often only adds noise. The
// call is traced and the exported config is attached to the span, so the values
// on the metric can be inspected per record without querying it.
func (c *Client) RecordConfigMetric(ctx context.Context) error {
	tracer := c.Tracer
	if tracer == nil {
		tracer = oteltrace.NewNoopTracerProvider().Tracer(defaultPackageName)
	}
	ctx, span := tracer.Start(ctx, "beholder.record_config")
	defer span.End()

	configGauge, configAttrs, err := createConfigMetric(c.Meter, c.Config)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return err
	}
	// The span carries the exact attribute set of the gauge, so a config snapshot
	// reads the same from traces as from the metric.
	span.SetAttributes(configAttrs...)
	configGauge.Record(ctx, 1, otelmetric.WithAttributes(configAttrs...))
	span.SetStatus(codes.Ok, "")
	return nil
}

// createConfigMetric creates a configuration info metric with Beholder settings as attributes.
func createConfigMetric(meter otelmetric.Meter, cfg Config) (otelmetric.Int64Gauge, []attribute.KeyValue, error) {
	configGauge, err := meter.Int64Gauge(
		"beholder.config.info",
		otelmetric.WithDescription("Beholder config info metric"),
		otelmetric.WithUnit("{info}"),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create beholder config info metric: %w", err)
	}

	configAttrs := []attribute.KeyValue{
		// Logging config
		attribute.Bool(
			"log_streaming_enabled", cfg.LogStreamingEnabled),
		attribute.String(
			"log_level", cfg.LogLevel.String()),
		attribute.Bool(
			"log_batch_processor", cfg.LogBatchProcessor),
		attribute.String(
			"log_export_interval", cfg.LogExportInterval.String()),
		attribute.String(
			"log_export_timeout", cfg.LogExportTimeout.String()),
		attribute.Int(
			"log_export_max_batch_size", cfg.LogExportMaxBatchSize),
		attribute.Int(
			"log_max_queue_size", cfg.LogMaxQueueSize),
		attribute.String(
			"log_compressor", cfg.LogCompressor),

		// Message emitter config
		attribute.Bool(
			"chip_ingress_enabled", cfg.ChipIngressEmitterEnabled),
		attribute.Bool(
			"emitter_batch_processor", cfg.EmitterBatchProcessor),
		attribute.String(
			"emitter_export_interval", cfg.EmitterExportInterval.String()),
		attribute.String(
			"emitter_export_timeout", cfg.EmitterExportTimeout.String()),
		attribute.Int(
			"emitter_export_max_batch_size", cfg.EmitterExportMaxBatchSize),
		attribute.Int(
			"emitter_max_queue_size", cfg.EmitterMaxQueueSize),

		// Tracing config
		attribute.Float64(
			"trace_sample_ratio", cfg.TraceSampleRatio),
		attribute.String(
			"trace_batch_timeout", cfg.TraceBatchTimeout.String()),
		attribute.String(
			"trace_compressor", cfg.TraceCompressor),

		// Metrics config
		attribute.String(
			"metric_reader_interval", cfg.MetricReaderInterval.String()),
		attribute.Int(
			"metric_export_batch_size", cfg.MetricExportBatchSize),
		attribute.Int(
			"metric_cardinality_limit", cfg.MetricCardinalityLimit),
		attribute.String(
			"metric_compressor", cfg.MetricCompressor),

		// Chip Ingress batch emitter config
		attribute.Bool(
			"chip_ingress_batch_emitter_enabled", cfg.ChipIngressBatchEmitterEnabled),
		attribute.Bool(
			"chip_domain_emitters_enabled", cfg.ChipDomainEmittersEnabled),
		attribute.Int(
			"chip_ingress_buffer_size", int(cfg.ChipIngressBufferSize)),
		attribute.Int(
			"chip_ingress_max_batch_size", int(cfg.ChipIngressMaxBatchSize)),
		attribute.String(
			"chip_ingress_send_interval", cfg.ChipIngressSendInterval.String()),
		attribute.String(
			"chip_ingress_send_timeout", cfg.ChipIngressSendTimeout.String()),
		attribute.String(
			"chip_ingress_drain_timeout", cfg.ChipIngressDrainTimeout.String()),
		attribute.Int(
			"chip_ingress_max_concurrent_sends", cfg.ChipIngressMaxConcurrentSends),
		attribute.Int(
			"chip_ingress_max_grpc_request_size", cfg.ChipIngressMaxGRPCRequestSize),

		// Auth config. Only the TTL is exposed: the headers themselves are credentials.
		attribute.String(
			"auth_headers_ttl", cfg.AuthHeadersTTL.String()),
	}

	return configGauge, configAttrs, nil
}

type shutdowner interface {
	Shutdown(ctx context.Context) error
}

func newTracerProvider(config Config, resource *sdkresource.Resource, auth Auth, creds credentials.TransportCredentials, statsHandler *exportStatsHandler) (*sdktrace.TracerProvider, *meteredTraceExporter, error) {
	ctx := context.Background()

	dialOpts := []grpc.DialOption{
		grpc.WithStatsHandler(statsHandler),
	}

	exporterOpts := []otlptracegrpc.Option{
		otlptracegrpc.WithTLSCredentials(creds),
		otlptracegrpc.WithEndpoint(config.OtelExporterGRPCEndpoint),
	}
	switch {
	// Rotating auth
	case auth != nil:
		dialOpts = append(dialOpts, authDialOpt(auth))
	// Static auth
	case len(config.AuthHeaders) > 0:
		exporterOpts = append(exporterOpts, otlptracegrpc.WithHeaders(config.AuthHeaders))
	// No auth
	default:
	}

	exporterOpts = append(exporterOpts, otlptracegrpc.WithDialOption(dialOpts...))
	switch compressor := config.TraceCompressor; compressor {
	case "none":
	case "":
		exporterOpts = append(exporterOpts, otlptracegrpc.WithCompressor(defaultGRPCCompressor))
	default:
		exporterOpts = append(exporterOpts, otlptracegrpc.WithCompressor(compressor))
	}
	if config.TraceRetryConfig != nil {
		// NOTE: By default, the retry is enabled in the OTel SDK
		exporterOpts = append(exporterOpts, otlptracegrpc.WithRetry(otlptracegrpc.RetryConfig{
			Enabled:         config.TraceRetryConfig.Enabled(),
			InitialInterval: config.TraceRetryConfig.GetInitialInterval(),
			MaxInterval:     config.TraceRetryConfig.GetMaxInterval(),
			MaxElapsedTime:  config.TraceRetryConfig.GetMaxElapsedTime(),
		}))
	}
	// note: context is used internally
	exporter, err := otlptracegrpc.New(ctx, exporterOpts...)
	if err != nil {
		return nil, nil, err
	}
	metered := newMeteredTraceExporter(exporter)

	batcherOpts := []sdktrace.BatchSpanProcessorOption{}
	if config.TraceBatchTimeout > 0 {
		batcherOpts = append(batcherOpts, sdktrace.WithBatchTimeout(config.TraceBatchTimeout)) // Default is 5s
	}
	opts := []sdktrace.TracerProviderOption{
		sdktrace.WithBatcher(metered, batcherOpts...),
		sdktrace.WithResource(resource),
		sdktrace.WithSampler(
			sdktrace.ParentBased(
				sdktrace.TraceIDRatioBased(config.TraceSampleRatio),
			),
		),
	}
	if config.TraceSpanExporter != nil {
		opts = append(opts, sdktrace.WithBatcher(config.TraceSpanExporter))
	}
	return sdktrace.NewTracerProvider(opts...), metered, nil
}

func newMeterProvider(cfg Config, resource *sdkresource.Resource, auth Auth, creds credentials.TransportCredentials, statsHandler *exportStatsHandler) (*sdkmetric.MeterProvider, *meteredMetricExporter, error) {
	ctx := context.Background()
	opts := []otlpmetricgrpc.Option{
		otlpmetricgrpc.WithTLSCredentials(creds),
		otlpmetricgrpc.WithEndpoint(cfg.OtelExporterGRPCEndpoint),
	}

	dialOpts := []grpc.DialOption{
		grpc.WithStatsHandler(statsHandler),
	}

	switch compressor := cfg.MetricCompressor; compressor {
	case "none":
	case "":
		opts = append(opts, otlpmetricgrpc.WithCompressor(defaultGRPCCompressor))
	default:
		opts = append(opts, otlpmetricgrpc.WithCompressor(compressor))
	}

	switch {
	// Rotating auth
	case auth != nil:
		dialOpts = append(dialOpts, authDialOpt(auth))
	// Static auth
	case len(cfg.AuthHeaders) > 0:
		opts = append(opts, otlpmetricgrpc.WithHeaders(cfg.AuthHeaders))
	// No auth
	default:
	}
	opts = append(opts, otlpmetricgrpc.WithDialOption(dialOpts...))

	if cfg.MetricRetryConfig != nil {
		// NOTE: By default, the retry is enabled in the OTel SDK
		opts = append(opts, otlpmetricgrpc.WithRetry(otlpmetricgrpc.RetryConfig{
			Enabled:         cfg.MetricRetryConfig.Enabled(),
			InitialInterval: cfg.MetricRetryConfig.GetInitialInterval(),
			MaxInterval:     cfg.MetricRetryConfig.GetMaxInterval(),
			MaxElapsedTime:  cfg.MetricRetryConfig.GetMaxElapsedTime(),
		}))
	}
	// note: context is unused internally
	exporter, err := otlpmetricgrpc.New(ctx, opts...)
	if err != nil {
		return nil, nil, err
	}

	metered := newMeteredMetricExporter(exporter)

	readerOpts := []sdkmetric.PeriodicReaderOption{
		sdkmetric.WithInterval(cfg.MetricReaderInterval), // Default is 10s
	}
	for _, p := range cfg.MetricProducers {
		readerOpts = append(readerOpts, sdkmetric.WithProducer(p))
	}

	mpOpts := append(cfg.metricOptions(),
		sdkmetric.WithReader(newPeriodicReader(metered, cfg.MetricExportBatchSize, readerOpts...)),
		sdkmetric.WithResource(resource),
	)
	return sdkmetric.NewMeterProvider(mpOpts...), metered, nil
}

// newLoggerOpts creates options for a logger exporter
func newLoggerOpts(cfg Config, auth Auth, creds credentials.TransportCredentials, statsHandler *exportStatsHandler) ([]otlploggrpc.Option, error) {
	dialOpts := []grpc.DialOption{
		grpc.WithStatsHandler(statsHandler),
	}

	opts := []otlploggrpc.Option{
		otlploggrpc.WithTLSCredentials(creds),
		otlploggrpc.WithEndpoint(cfg.OtelExporterGRPCEndpoint),
	}
	switch compressor := cfg.LogCompressor; compressor {
	case "none":
	case "":
		opts = append(opts, otlploggrpc.WithCompressor(defaultGRPCCompressor))
	default:
		opts = append(opts, otlploggrpc.WithCompressor(compressor))
	}
	// Log exporter auth
	switch {
	// Rotating auth
	case auth != nil:
		dialOpts = append(dialOpts, authDialOpt(auth))
	// Static auth
	case len(cfg.AuthHeaders) > 0:
		opts = append(opts, otlploggrpc.WithHeaders(cfg.AuthHeaders))
	// No auth
	default:
	}

	opts = append(opts, otlploggrpc.WithDialOption(dialOpts...))

	if cfg.LogRetryConfig != nil {
		// NOTE: By default, the retry is enabled in the OTel SDK
		opts = append(opts, otlploggrpc.WithRetry(otlploggrpc.RetryConfig{
			Enabled:         cfg.LogRetryConfig.Enabled(),
			InitialInterval: cfg.LogRetryConfig.GetInitialInterval(),
			MaxInterval:     cfg.LogRetryConfig.GetMaxInterval(),
			MaxElapsedTime:  cfg.LogRetryConfig.GetMaxElapsedTime(),
		}))
	}
	return opts, nil
}

// newLoggerProviderOpts creates logger provider options for application logs
func newLoggerProviderOpts(cfg Config, baseResource *sdkresource.Resource, sharedLogExporter sdklog.Exporter) ([]sdklog.LoggerProviderOption, error) {
	var loggerProcessor sdklog.Processor
	if cfg.LogBatchProcessor {
		batchProcessorOpts := []sdklog.BatchProcessorOption{}
		if cfg.LogExportTimeout > 0 {
			batchProcessorOpts = append(batchProcessorOpts, sdklog.WithExportTimeout(cfg.LogExportTimeout)) // Default is 30s
		}
		if cfg.LogExportMaxBatchSize > 0 {
			batchProcessorOpts = append(batchProcessorOpts, sdklog.WithExportMaxBatchSize(cfg.LogExportMaxBatchSize)) // Default is 512, must be <= maxQueueSize
		}
		if cfg.LogExportInterval > 0 {
			batchProcessorOpts = append(batchProcessorOpts, sdklog.WithExportInterval(cfg.LogExportInterval)) // Default is 1s
		}
		if cfg.LogMaxQueueSize > 0 {
			batchProcessorOpts = append(batchProcessorOpts, sdklog.WithMaxQueueSize(cfg.LogMaxQueueSize)) // Default is 2048
		}
		loggerProcessor = sdklog.NewBatchProcessor(
			sharedLogExporter,
			batchProcessorOpts...,
		)
	} else {
		loggerProcessor = sdklog.NewSimpleProcessor(sharedLogExporter)
	}

	loggerAttributes := []attribute.KeyValue{
		attribute.String(AttrKeyDataType, "zap_log_message"),
	}
	loggerResource, err := sdkresource.Merge(
		sdkresource.NewSchemaless(loggerAttributes...),
		baseResource,
	)
	if err != nil {
		return nil, err
	}

	return []sdklog.LoggerProviderOption{
		sdklog.WithResource(loggerResource),
		sdklog.WithProcessor(loggerProcessor),
	}, nil
}

// newMessageLoggerProviderOpts creates logger provider options for custom message emitter
func newMessageLoggerProviderOpts(cfg Config, baseResource *sdkresource.Resource, sharedLogExporter sdklog.Exporter) ([]sdklog.LoggerProviderOption, error) {
	var messageLogProcessor sdklog.Processor
	// EmitterBatchProcessor=true uses async batching for custom-message logs;
	// false uses a simple processor that exports each record immediately.
	if cfg.EmitterBatchProcessor {
		batchProcessorOpts := []sdklog.BatchProcessorOption{}
		if cfg.EmitterExportTimeout > 0 {
			batchProcessorOpts = append(batchProcessorOpts, sdklog.WithExportTimeout(cfg.EmitterExportTimeout)) // Default is 30s
		}
		if cfg.EmitterExportMaxBatchSize > 0 {
			batchProcessorOpts = append(batchProcessorOpts, sdklog.WithExportMaxBatchSize(cfg.EmitterExportMaxBatchSize)) // Default is 512, must be <= maxQueueSize
		}
		if cfg.EmitterExportInterval > 0 {
			batchProcessorOpts = append(batchProcessorOpts, sdklog.WithExportInterval(cfg.EmitterExportInterval)) // Default is 1s
		}
		if cfg.EmitterMaxQueueSize > 0 {
			batchProcessorOpts = append(batchProcessorOpts, sdklog.WithMaxQueueSize(cfg.EmitterMaxQueueSize)) // Default is 2048
		}
		messageLogProcessor = sdklog.NewBatchProcessor(
			sharedLogExporter,
			batchProcessorOpts...,
		)
	} else {
		messageLogProcessor = sdklog.NewSimpleProcessor(sharedLogExporter)
	}

	messageAttributes := []attribute.KeyValue{
		attribute.String(AttrKeyDataType, "custom_message"),
	}
	messageLoggerResource, err := sdkresource.Merge(
		sdkresource.NewSchemaless(messageAttributes...),
		baseResource,
	)
	if err != nil {
		return nil, err
	}

	return []sdklog.LoggerProviderOption{
		sdklog.WithResource(messageLoggerResource),
		sdklog.WithProcessor(messageLogProcessor),
	}, nil
}
