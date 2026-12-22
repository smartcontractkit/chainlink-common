// Package services provides primitives for building and managing long-running services.
//
// Most implementations should use [New] or [NewEngine] together with [Engine] to get
// idempotent lifecycle state management, sub-service orchestration, tracked goroutines,
// health reporting, logging, and tracing. Lower-level implementations can embed
// [StateMachine] directly.
//
// The package also provides helpers for managing groups of services ([MultiStart],
// [MultiCloser], [CloseAll]), monitoring health ([HealthReporter], [HealthChecker]),
// and coordinating shutdown and periodic work ([StopChan], [StopRChan], [NewTicker],
// [TickerConfig], [WaitGroup]).
package services

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/exp/maps"

	"github.com/smartcontractkit/chainlink-common/pkg/logger"
	"github.com/smartcontractkit/chainlink-common/pkg/timeutil"
)

// Service represents a long-running service inside the Application.
//
// The simplest way to implement a Service is via [New] or [NewEngine].
//
// For other cases, consider embedding a [StateMachine] to implement these
// calls in a safe manner.
type Service interface {
	// Start the service.
	//  - Must return promptly if the context is cancelled.
	//  - Must not retain the context after returning (only applies to start-up)
	//  - Must not depend on external resources (no blocking network calls)
	Start(context.Context) error
	// Close stops the Service.
	// Invariants: Usually after this call the Service cannot be started
	// again, you need to build a new Service to do so.
	//
	// See [MultiCloser].
	Close() error

	HealthReporter
}

// Engine manages service internals like health, goroutine tracking, and shutdown signals.
// See [NewEngine].
type Engine struct {
	StopChan
	logger.SugaredLogger

	tracer trace.Tracer

	wg sync.WaitGroup

	svc     *service
	conds   map[string]error
	condsMu sync.RWMutex
}

// Go runs fn in a tracked goroutine that blocks closing the service until fn returns.
// The passed [context.Context] is cancelled when the service closes.
//
// If this operation runs continuously in the background, then do not trace it.
// If this operation will terminate, consider tracing via [Engine.Tracer]:
//
//	v.eng.Go(func(ctx context.Context) {
//		ctx, span := v.eng.Tracer().Start(ctx, "MyOperationName")
//		defer span.End()
//	})
func (e *Engine) Go(fn func(context.Context)) {
	e.wg.Go(func() {
		ctx, cancel := e.NewCtx()
		defer cancel()
		fn(ctx)
	})
}

// GoCtx is like [Engine.Go] but derives the tracked goroutine's context from ctx,
// cancelling when either ctx is done or the service closes.
// Use [context.WithoutCancel] if the function should continue running after ctx is cancelled.
func (e *Engine) GoCtx(ctx context.Context, fn func(context.Context)) {
	e.wg.Go(func() {
		ctx, cancel := e.Ctx(ctx)
		defer cancel()
		fn(ctx)
	})
}

// GoTick is like [Engine.Go] but calls fn for each tick of ticker, calling ticker.Stop
// automatically when the goroutine exits.
//
//	v.eng.GoTick(services.NewTicker(time.Minute), v.method)
//
// Consider tracing each tick via [Engine.Tracer]:
//
//	v.eng.GoTick(services.NewTicker(time.Minute), func(ctx context.Context) {
//		ctx, span := v.eng.Tracer().Start(ctx, "MyOperationName")
//		defer span.End()
//	})
func (e *Engine) GoTick(ticker *timeutil.Ticker, fn func(context.Context)) {
	e.Go(func(ctx context.Context) {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				fn(ctx)
			}
		}
	})
}

// Tracer returns the OpenTelemetry tracer scoped to this service's logger name.
func (e *Engine) Tracer() trace.Tracer {
	return e.tracer
}

// EmitHealthErr records a one-shot error buffered and flushed on the next [HealthReporter.HealthReport] call.
// For persistent error conditions that remain unhealthy until cleared, see [Engine.SetHealthCond].
func (e *Engine) EmitHealthErr(err error) { e.svc.emitHealthErr(err) }

// IfStarted holds the state read lock and calls fn only if the service is started,
// preventing [Service.Close] from completing concurrently. If the service is not started,
// fn is not called and an error is returned.
func (e *Engine) IfStarted(fn func() error) error { return e.svc.ifStarted(fn) }

// IfNotStopped holds the state read lock and calls fn only if the service is not stopped,
// preventing [Service.Close] from completing concurrently. If the service is stopped,
// fn is not called and an error is returned.
func (e *Engine) IfNotStopped(fn func() error) error { return e.svc.ifNotStopped(fn) }

// AddSubServices registers dependent [Service] values to start before ([Service.Start])
// and close after ([Service.Close]) this service.
// Nil and typed-nil services are ignored.
// Panics if called after Start has been called.
func (e *Engine) AddSubServices(subs ...Service) {
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	e.svc.assertUnstartedLocked()
	for _, sub := range subs {
		if !isNilService(sub) {
			e.svc.subs = append(e.svc.subs, sub)
		}
	}
}

// AddSub registers sub as a dependent [Service] and returns it with its concrete type preserved.
// Nil and typed-nil services are ignored.
// Panics if called after Start has been called.
func (e *Engine) AddSub[S Service](sub S) S {
	e.AddSubServices(sub)
	return sub
}

// AddSubErr registers sub as a dependent [Service] if err is nil, returning sub and err unchanged.
// Nil and typed-nil services are ignored.
// Panics if err is nil and called after Start has been called.
func (e *Engine) AddSubErr[S Service](sub S, err error) (S, error) {
	if err != nil {
		return sub, err
	}
	e.AddSubServices(sub)
	return sub, nil
}

// NewSubEngine creates a child [Service] and [Engine] named after name under e's logger and registers
// it as a dependent service of e.
// Panics if called after Start has been called.
func (e *Engine) NewSubEngine(name string) (Service, *Engine) {
	sub, subEng := NewEngine(name, e.SugaredLogger)
	e.AddSubServices(sub)
	return sub, subEng
}

// OnStart registers fn to run when [Service.Start] runs, after any sub-services have started.
// If fn returns an error, any started sub-services are closed to roll back startup and any
// [Engine.OnClose] hook does not run.
// A nil fn is a no-op. Panics if a non-nil hook was already registered or after Start has been called.
func (e *Engine) OnStart(fn func(context.Context) error) {
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	e.svc.assertUnstartedLocked()
	if fn == nil {
		return
	}
	if e.svc.startFn != nil {
		panic(fmt.Sprintf("service %s: OnStart already registered", e.svc.name))
	}
	e.svc.startFn = fn
}

// OnClose registers fn to run when [Service.Close] runs, after [StopChan] is closed and
// tracked goroutines exit, and before any sub-services are closed.
// A nil fn is a no-op. Panics if a non-nil hook was already registered or after Start has been called.
func (e *Engine) OnClose(fn func() error) {
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	e.svc.assertUnstartedLocked()
	if fn == nil {
		return
	}
	if e.svc.closeFn != nil {
		panic(fmt.Sprintf("service %s: OnClose already registered", e.svc.name))
	}
	e.svc.closeFn = fn
}

// SetHealthCond records an error under condition, causing this service's [HealthReporter.HealthReport]
// entry (keyed by [HealthReporter.Name]) to report "%s: %w" until [Engine.ClearHealthCond] is called
// with the same condition.
func (e *Engine) SetHealthCond(condition string, err error) {
	e.condsMu.Lock()
	defer e.condsMu.Unlock()
	e.conds[condition] = fmt.Errorf("%s: %w", condition, err)
}

// ClearHealthCond removes the condition and error recorded by [Engine.SetHealthCond].
func (e *Engine) ClearHealthCond(condition string) {
	e.condsMu.Lock()
	defer e.condsMu.Unlock()
	delete(e.conds, condition)
}

// NewHealthCond causes an unhealthy report until the returned clear function is called.
// Use this for simple cases where the function can be kept in scope, and prefer to defer it inline if possible:
//
//	defer e.NewHealthCond(fmt.Errorf("foo bar: %w", err))()
//
// See [Engine.SetHealthCond] for an alternative API.
func (e *Engine) NewHealthCond(err error) (clear func()) {
	cond := uuid.NewString()
	e.SetHealthCond(cond, err)
	return func() { e.ClearHealthCond(cond) }
}

func (e *Engine) clearCond() error {
	e.condsMu.RLock()
	errs := maps.Values(e.conds)
	e.condsMu.RUnlock()
	return errors.Join(errs...)
}

// NewEngine returns a new [Service] and its [Engine] for managing health, goroutines, logging,
// sub-services, and lifecycle hooks.
//
// name is required. It is logged on Start and Close, and appended to lggr via Named(name) to form
// the fully qualified [HealthReporter.Name] and OpenTelemetry tracer name. It must be unique among
// services sharing the same logger.
//   - You *should* embed the [Service], in order to inherit its methods.
//   - You *should not* embed the [Engine]; store it in an unexported field, or omit it from the
//     struct if it is only needed during construction.
//
// For example:
//
//	svc, eng := services.NewEngine("MyType", lggr)
//	t := &myType{
//		Service: svc,
//		eng:     eng,
//		sub:     eng.AddSub(newSub(eng)),
//	}
//	eng.OnStart(t.start)
//	eng.OnClose(t.close)
func NewEngine(name string, lggr logger.Logger) (Service, *Engine) {
	s := newService(name, logger.Sugared(lggr))
	return s, &s.eng
}

// New returns a new [Service] without an [Engine], for services that only need lifecycle tracking
// and logging.
//
// name is required. It is logged on Start and Close, and appended to lggr via Named(name) to form
// the fully qualified [HealthReporter.Name]. It must be unique among services sharing the same logger.
//   - You *should* embed the [Service], in order to inherit its methods.
func New(name string, lggr logger.Logger) Service {
	return newService(name, logger.Sugared(lggr))
}

func newService(name string, lggr logger.SugaredLogger) *service {
	lggr = lggr.Named(name)
	s := &service{
		name: name,
		eng: Engine{
			StopChan:      make(StopChan),
			SugaredLogger: lggr,
			tracer:        otel.GetTracerProvider().Tracer(lggr.Name()),
			conds:         make(map[string]error),
		},
	}
	s.eng.svc = s // give Engine access to service methods
	return s
}

// Config is a configuration for constructing a Service, typically with an Engine, to be embedded and extended as part
// of a Service implementation.
//
// Deprecated: Use [New] or [NewEngine].
type Config struct {
	// Name is required. It will be logged shorthand on Start and Close, and appended to the logger name.
	// It must be unique among services sharing the same logger, in order to ensure uniqueness of the fully qualified name.
	Name string
	// NewSubServices is an optional constructor for dependent Services to Start and Close along with this one.
	NewSubServices func(logger.Logger) []Service
	// Start is an optional hook called after starting SubServices.
	Start func(context.Context) error
	// Close is an optional hook called before closing SubServices.
	Close func() error
}

// NewServiceEngine returns a new Service defined by Config, and an Engine for managing health, goroutines, and logging.
//   - You *should* embed the Service, in order to inherit the methods.
//   - You *should not* embed the Engine. Use an unexported field instead.
//
// For example:
//
//	type myType struct {
//		services.Service
//		eng *services.Engine
//	}
//	t := myType{}
//	t.Service, t.eng = services.Config{
//		Name: "MyType",
//		Start: t.start,
//		Close: t.close,
//	}.NewServiceEngine(lggr)
//
// Deprecated: Use [NewEngine].
func (c Config) NewServiceEngine(lggr logger.Logger) (Service, *Engine) {
	s := c.new(logger.Sugared(lggr))
	return s, &s.eng
}

// NewService returns a new Service defined by Config.
//   - You *should* embed the Service, in order to inherit the methods.
//
// Deprecated: Use [New].
func (c Config) NewService(lggr logger.Logger) Service {
	return c.new(logger.Sugared(lggr))
}

func (c Config) new(lggr logger.SugaredLogger) *service {
	s := newService(c.Name, lggr)
	if c.NewSubServices != nil {
		s.eng.AddSubServices(c.NewSubServices(s.eng.SugaredLogger)...)
	}
	if c.Start != nil {
		s.eng.OnStart(c.Start)
	}
	if c.Close != nil {
		s.eng.OnClose(c.Close)
	}
	return s
}

func isNilService(s Service) bool {
	if s == nil {
		return true
	}
	v := reflect.ValueOf(s)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Chan, reflect.Func:
		return v.IsNil()
	default:
		return false
	}
}

type service struct {
	StateMachine
	mu      sync.RWMutex
	name    string
	startFn func(context.Context) error
	closeFn func() error
	eng     Engine
	subs    []Service
}

func (s *service) assertUnstartedLocked() {
	if st := s.loadState(); st != stateUnstarted {
		panic(fmt.Sprintf("service %s cannot be configured in state %s", s.name, st))
	}
}

func (s *service) getSubs() []Service {
	s.mu.RLock()
	subs := s.subs
	s.mu.RUnlock()
	return subs
}

// Ready implements [HealthReporter.Ready] and extends [StateMachine.Ready] to include sub-service
// readiness as well.
func (s *service) Ready() (err error) {
	err = s.StateMachine.Ready()
	for _, sub := range s.getSubs() {
		err = errors.Join(err, sub.Ready())
	}
	return
}

// Healthy overrides [StateMachine.Healthy] and extends it to include Engine errors as well.
// Do not override this method in your service. Instead, report errors via the Engine.
func (s *service) Healthy() (err error) {
	err = s.StateMachine.Healthy()
	if err == nil {
		err = s.eng.clearCond()
	}
	return
}

func (s *service) HealthReport() map[string]error {
	m := map[string]error{s.Name(): s.Healthy()}
	for _, sub := range s.getSubs() {
		CopyHealth(m, sub.HealthReport())
	}
	return m
}

func (s *service) Name() string { return s.eng.Name() }

func (s *service) Start(ctx context.Context) error {
	return s.StartOnce(s.name, func() error {
		s.mu.RLock()
		subs := s.subs
		startFn := s.startFn
		s.mu.RUnlock()

		var span trace.Span
		ctx, span := s.eng.tracer.Start(ctx, "Start")
		defer span.End()

		s.eng.Info("Starting")
		var ms MultiStart
		if len(subs) > 0 {
			s.eng.Infof("Starting %d sub-services", len(subs))
			for _, sub := range subs {
				if err := ms.Start(ctx, sub); err != nil {
					s.eng.Errorw("Failed to start sub-service", "name", sub.Name(), "error", err)
					return fmt.Errorf("failed to start sub-service %s of %s: %w", sub.Name(), s.name, err)
				}
			}
		}
		if startFn != nil {
			if err := startFn(ctx); err != nil {
				// The hook failed after the subs started: roll them back, since Close()
				// refuses from StartFailed and nothing else would ever close them.
				return ms.CloseBecause(fmt.Errorf("failed to start service %s: %w", s.name, err))
			}
		}
		s.eng.Info("Started")
		return nil
	})
}

func (s *service) Close() error {
	return s.StopOnce(s.name, func() (err error) {
		s.mu.RLock()
		closeFn := s.closeFn
		subs := s.subs
		s.mu.RUnlock()

		s.eng.Info("Closing")
		defer s.eng.Info("Closed")

		close(s.eng.StopChan)
		s.eng.wg.Wait()

		if closeFn != nil {
			err = closeFn()
		}

		if len(subs) == 0 {
			return
		}
		s.eng.Infof("Closing %d sub-services", len(subs))
		err = errors.Join(err, MultiCloser(subs).Close())
		return
	})
}

func (s *service) emitHealthErr(err error) { s.SvcErrBuffer.Append(err) }

func (s *service) ifStarted(fn func() error) (err error) {
	if !s.IfStarted(func() { err = fn() }) {
		return fmt.Errorf("service is %s, not started", s.State())
	}
	return
}

func (s *service) ifNotStopped(fn func() error) (err error) {
	if !s.IfNotStopped(func() { err = fn() }) {
		return errors.New("service is stopped")
	}
	return
}
