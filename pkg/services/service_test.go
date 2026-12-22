package services_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-common/pkg/logger"
	"github.com/smartcontractkit/chainlink-common/pkg/services"
)

type testSub struct {
	services.Service
	eng   *services.Engine
	tag   string
	onLog *[]string
}

func newTestSub(name, tag string, lggr logger.Logger, logMu *sync.Mutex, events *[]string) *testSub {
	svc, eng := services.NewEngine(name, lggr)
	sub := &testSub{Service: svc, eng: eng, tag: tag, onLog: events}
	eng.OnStart(func(context.Context) error {
		if logMu != nil && events != nil {
			logMu.Lock()
			*events = append(*events, "start:"+name)
			logMu.Unlock()
		}
		return nil
	})
	eng.OnClose(func() error {
		if logMu != nil && events != nil {
			logMu.Lock()
			*events = append(*events, "close:"+name)
			logMu.Unlock()
		}
		return nil
	})
	return sub
}

type altSub struct {
	services.Service
	altOnly string
}

func newAltSub(name string, lggr logger.Logger) *altSub {
	return &altSub{
		Service: services.New(name, lggr),
		altOnly: "ok",
	}
}

type valueService struct {
	name string
}

func (v valueService) Start(context.Context) error    { return nil }
func (v valueService) Close() error                   { return nil }
func (v valueService) Ready() error                   { return nil }
func (v valueService) HealthReport() map[string]error { return map[string]error{v.name: nil} }
func (v valueService) Name() string                   { return v.name }

func TestNewAndNewEngineLifecycle(t *testing.T) {
	lggr := logger.Test(t)

	svcOnly := services.New("OnlyService", lggr)
	assert.Equal(t, "OnlyService", svcOnly.Name())
	require.Error(t, svcOnly.Ready())
	assert.Error(t, svcOnly.HealthReport()["OnlyService"])

	require.NoError(t, svcOnly.Start(t.Context()))
	require.NoError(t, svcOnly.Ready())
	assert.NoError(t, svcOnly.HealthReport()["OnlyService"])

	require.NoError(t, svcOnly.Close())
	require.Error(t, svcOnly.Ready())
	assert.Error(t, svcOnly.HealthReport()["OnlyService"])

	svc, eng := services.NewEngine("WithEngine", lggr)
	assert.Equal(t, "WithEngine", svc.Name())
	assert.Equal(t, "WithEngine", eng.Name())

	require.Error(t, svc.Ready())
	require.NoError(t, svc.Start(t.Context()))
	require.NoError(t, svc.Ready())

	eng.SetHealthCond("degraded", errors.New("boom"))
	report := svc.HealthReport()
	require.ErrorContains(t, report["WithEngine"], "degraded: boom")

	eng.ClearHealthCond("degraded")
	assert.NoError(t, svc.HealthReport()["WithEngine"])

	require.NoError(t, svc.Close())
	require.Error(t, svc.Ready())
}

func TestEngineAddSubAndHookOrdering(t *testing.T) {
	lggr := logger.Test(t)
	var mu sync.Mutex
	var events []string

	svc, eng := services.NewEngine("Parent", lggr)
	sub := eng.AddSub(newTestSub("Child", "concrete-field", eng, &mu, &events))
	assert.Equal(t, "concrete-field", sub.tag)
	assert.Equal(t, "Parent.Child", sub.Name())

	eng.OnStart(func(context.Context) error {
		mu.Lock()
		events = append(events, "start:Parent")
		mu.Unlock()
		return nil
	})
	eng.OnClose(func() error {
		mu.Lock()
		events = append(events, "close:Parent")
		mu.Unlock()
		return nil
	})

	require.Error(t, svc.Ready())
	require.NoError(t, svc.Start(t.Context()))
	require.NoError(t, svc.Ready())

	sub.eng.SetHealthCond("childCond", errors.New("bad"))
	report := svc.HealthReport()
	require.NoError(t, report["Parent"])
	require.ErrorContains(t, report["Parent.Child"], "childCond: bad")

	sub.eng.ClearHealthCond("childCond")
	require.NoError(t, report["Parent"])
	assert.NoError(t, svc.HealthReport()["Parent.Child"])

	require.NoError(t, svc.Close())
	require.Error(t, svc.Ready())
	assert.Equal(t, []string{"start:Child", "start:Parent", "close:Parent", "close:Child"}, events)
}

func TestEngineAddSubErr(t *testing.T) {
	lggr := logger.Test(t)
	svc, eng := services.NewEngine("Parent", lggr)

	build := func(name string, fail bool) (*testSub, error) {
		if fail {
			return nil, errors.New("init failed")
		}
		return newTestSub(name, "ok", eng, nil, nil), nil
	}

	okSub, err := eng.AddSubErr(build("Good", false))
	require.NoError(t, err)
	require.NotNil(t, okSub)
	assert.Equal(t, "ok", okSub.tag)

	badSub, err := eng.AddSubErr(build("Bad", true))
	require.ErrorContains(t, err, "init failed")
	assert.Nil(t, badSub)

	require.NoError(t, svc.Start(t.Context()))
	report := svc.HealthReport()
	assert.Contains(t, report, "Parent")
	assert.Contains(t, report, "Parent.Good")
	assert.NotContains(t, report, "Parent.Bad")
	require.NoError(t, svc.Close())
}

func TestEngineAddSubSliceAndMixedServices(t *testing.T) {
	lggr := logger.Test(t)
	svc, eng := services.NewEngine("Parent", lggr)

	typedSlice := []services.Service{
		newTestSub("S1", "t1", eng, nil, nil),
		newTestSub("S2", "t2", eng, nil, nil),
	}
	eng.AddSubServices(typedSlice...)

	alt := newAltSub("Alt", eng)
	other := newTestSub("Other", "o", eng, nil, nil)
	eng.AddSubServices(alt, other)

	require.NoError(t, svc.Start(t.Context()))
	report := svc.HealthReport()
	assert.Contains(t, report, "Parent")
	assert.Contains(t, report, "Parent.S1")
	assert.Contains(t, report, "Parent.S2")
	assert.Contains(t, report, "Parent.Alt")
	assert.Contains(t, report, "Parent.Other")
	require.NoError(t, svc.Close())
}

func TestEngineNewSubEngine(t *testing.T) {
	lggr := logger.Test(t)
	parentSvc, parentEng := services.NewEngine("Parent", lggr)

	var childStarted, childClosed atomic.Bool
	childSvc, childEng := parentEng.NewSubEngine("Worker")
	assert.Equal(t, "Parent.Worker", childSvc.Name())
	assert.Equal(t, "Parent.Worker", childEng.Name())

	childEng.OnStart(func(context.Context) error {
		childStarted.Store(true)
		return nil
	})
	childEng.OnClose(func() error {
		childClosed.Store(true)
		return nil
	})

	require.NoError(t, parentSvc.Start(t.Context()))
	assert.True(t, childStarted.Load())

	childEng.SetHealthCond("stuck", errors.New("timeout"))
	report := parentSvc.HealthReport()
	require.NoError(t, report["Parent"])
	require.ErrorContains(t, report["Parent.Worker"], "stuck: timeout")

	childEng.ClearHealthCond("stuck")
	assert.NoError(t, parentSvc.HealthReport()["Parent.Worker"])

	require.NoError(t, parentSvc.Close())
	assert.True(t, childClosed.Load())
}

func TestEngineNilAndValueServiceHandling(t *testing.T) {
	lggr := logger.Test(t)
	svc, eng := services.NewEngine("Parent", lggr)

	var typedNil *testSub

	// Untyped nil and typed nil must be ignored safely across all registration methods.
	eng.AddSubServices(nil, typedNil, valueService{name: "Val"})
	assert.Nil(t, eng.AddSub(typedNil))

	retNil, err := eng.AddSubErr(typedNil, nil)
	require.NoError(t, err)
	assert.Nil(t, retNil)

	require.NoError(t, svc.Start(t.Context()))
	require.NoError(t, svc.Ready())
	report := svc.HealthReport()
	assert.Len(t, report, 2)
	assert.Contains(t, report, "Parent")
	assert.Contains(t, report, "Val")
	require.NoError(t, svc.Close())
}

func TestEngineStartHookFailureRollsBackSubsWithoutOnClose(t *testing.T) {
	lggr := logger.Test(t)
	svc, eng := services.NewEngine("Parent", lggr)

	sub := &startRecorder{}
	eng.AddSub(sub)

	var onCloseCalled atomic.Bool
	eng.OnStart(func(context.Context) error {
		return errors.New("start hook failed")
	})
	eng.OnClose(func() error {
		onCloseCalled.Store(true)
		return nil
	})

	err := svc.Start(t.Context())
	require.ErrorContains(t, err, "start hook failed")
	assert.True(t, sub.closed.Load(), "started sub-service must be rolled back on OnStart failure")
	assert.False(t, onCloseCalled.Load(), "OnClose must not run when Start failed")
}

func TestEngineSetupPanics(t *testing.T) {
	lggr := logger.Test(t)

	t.Run("duplicate non-nil OnStart panics", func(t *testing.T) {
		_, eng := services.NewEngine("DupStart", lggr)
		eng.OnStart(nil) // nil is a no-op
		eng.OnStart(func(context.Context) error { return nil })
		eng.OnStart(nil) // nil remains a no-op
		assert.Panics(t, func() {
			eng.OnStart(func(context.Context) error { return nil })
		})
	})

	t.Run("duplicate non-nil OnClose panics", func(t *testing.T) {
		_, eng := services.NewEngine("DupClose", lggr)
		eng.OnClose(nil)
		eng.OnClose(func() error { return nil })
		eng.OnClose(nil)
		assert.Panics(t, func() {
			eng.OnClose(func() error { return nil })
		})
	})

	t.Run("configuring after Start panics", func(t *testing.T) {
		svc, eng := services.NewEngine("AfterStart", lggr)
		require.NoError(t, svc.Start(t.Context()))
		defer func() { _ = svc.Close() }()

		sub := newTestSub("Child", "tag", lggr, nil, nil)
		assert.Panics(t, func() { eng.AddSubServices(sub) })
		assert.Panics(t, func() { eng.AddSub(sub) })
		assert.Panics(t, func() { _, _ = eng.AddSubErr(sub, nil) })
		assert.Panics(t, func() { eng.NewSubEngine("Worker") })
		assert.Panics(t, func() { eng.OnStart(func(context.Context) error { return nil }) })
		assert.Panics(t, func() { eng.OnClose(func() error { return nil }) })

		// AddSubErr with non-nil error does not attempt registration.
		_, err := eng.AddSubErr(sub, errors.New("boom"))
		require.Error(t, err)
	})
}

func TestEngineConcurrentHealthAndStartup(t *testing.T) {
	lggr := logger.Test(t)

	// 1. Concurrent Ready/HealthReport polling while registering sub-services before Start.
	svc, eng := services.NewEngine("ConcurrentPreStart", lggr)
	var stopPolling atomic.Bool
	var pollWg sync.WaitGroup
	pollWg.Go(func() {
		for !stopPolling.Load() {
			_ = svc.Ready()
			_ = svc.HealthReport()
		}
	})

	for i := range 25 {
		eng.AddSub(newAltSub(fmt.Sprintf("Sub-%d", i), eng))
	}
	stopPolling.Store(true)
	pollWg.Wait()

	// 2. Ready/HealthReport during Start must not deadlock while StateMachine lock is held.
	startEntered := make(chan struct{})
	allowFinish := make(chan struct{})
	svc2, eng2 := services.NewEngine("ConcurrentStart", lggr)
	eng2.AddSub(newAltSub("Sub", eng2))
	eng2.OnStart(func(context.Context) error {
		close(startEntered)
		<-allowFinish
		return nil
	})

	var startWg sync.WaitGroup
	startWg.Go(func() {
		assert.NoError(t, svc2.Start(t.Context()))
	})

	<-startEntered
	require.Error(t, svc2.Ready())
	report := svc2.HealthReport()
	assert.Contains(t, report, "ConcurrentStart")
	assert.Contains(t, report, "ConcurrentStart.Sub")

	close(allowFinish)
	startWg.Wait()
	require.NoError(t, svc2.Ready())
	require.NoError(t, svc2.Close())
}

func TestConfigBackwardsCompatibility(t *testing.T) {
	lggr := logger.Test(t)

	s1 := services.Config{Name: "SimpleConfig"}.NewService(lggr) //nolint:staticcheck // SA1019: testing deprecated Config backwards compatibility
	require.NoError(t, s1.Start(t.Context()))
	require.NoError(t, s1.Ready())
	require.NoError(t, s1.Close())

	var started, closed atomic.Bool
	var sub *testSub
	var typedNil *testSub

	svc, eng := services.Config{ //nolint:staticcheck // SA1019: testing deprecated Config backwards compatibility
		Name: "FullConfig",
		NewSubServices: func(subLggr logger.Logger) []services.Service {
			sub = newTestSub("Child", "c", subLggr, nil, nil)
			return []services.Service{sub, nil, typedNil}
		},
		Start: func(context.Context) error {
			started.Store(true)
			return nil
		},
		Close: func() error {
			closed.Store(true)
			return nil
		},
	}.NewServiceEngine(lggr) //nolint:staticcheck // SA1019: testing deprecated Config backwards compatibility

	assert.Equal(t, "FullConfig", svc.Name())
	assert.Equal(t, "FullConfig", eng.Name())
	assert.Equal(t, "FullConfig.Child", sub.Name())

	require.NoError(t, svc.Start(t.Context()))
	assert.True(t, started.Load())
	require.NoError(t, svc.Ready())
	assert.NoError(t, svc.HealthReport()["FullConfig.Child"])

	require.NoError(t, svc.Close())
	assert.True(t, closed.Load())
}

// startRecorder is a sub-service that starts successfully and records whether Close ran.
type startRecorder struct {
	closed atomic.Bool
}

func (s *startRecorder) Start(context.Context) error { return nil }
func (s *startRecorder) Close() error                { s.closed.Store(true); return nil }
func (s *startRecorder) Name() string                { return "startRecorder" }
func (s *startRecorder) Ready() error                { return nil }
func (s *startRecorder) Healthy() error              { return nil }
func (s *startRecorder) HealthReport() map[string]error {
	return map[string]error{s.Name(): nil}
}

// A parent's Start hook failing after its sub-services started must roll them back:
// Close refuses from the StartFailed state, so nothing else would ever close them.
func TestStartHookFailureRollsBackSubServices(t *testing.T) {
	sub := &startRecorder{}
	parent := services.Config{ //nolint:staticcheck // SA1019: testing deprecated Config backwards compatibility
		Name:           "parent",
		NewSubServices: func(logger.Logger) []services.Service { return []services.Service{sub} },
		Start:          func(context.Context) error { return errors.New("hook failed") },
	}.NewService(logger.Test(t)) //nolint:staticcheck // SA1019: testing deprecated Config backwards compatibility

	err := parent.Start(t.Context())
	require.ErrorContains(t, err, "hook failed")
	assert.True(t, sub.closed.Load(), "the started sub-service was rolled back by the failed start")
}
