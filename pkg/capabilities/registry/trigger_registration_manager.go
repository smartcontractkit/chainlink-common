package registry

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/smartcontractkit/chainlink-common/pkg/capabilities"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"
)

// Caches all trigger registrations and replays them when the underlying capability is updated.
// Owns channels passed to the higher layer (Engine or Don2Don) and goroutines forwarding events
// from the underlying capability.
// NOT thread-safe - the caller is responsible for locking.
type triggerRegistrationManager struct {
	lggr    logger.Logger
	regs    map[string]*triggerRegistration
	timings replaceTimings

	// generation counts the calls of rebind. A replay is for one generation.
	generation uint64
	// stopReplay stops the replay of the current generation. Nil when there is none.
	stopReplay context.CancelFunc
	// replays is done when no replay runs.
	replays sync.WaitGroup
}

type triggerRegistration struct {
	request capabilities.TriggerRegistrationRequest
	outCh   chan capabilities.TriggerResponse
	cancel  context.CancelFunc // used to shut down the forwarding goroutine when the trigger is unregistered
	done    chan struct{}      // closed by forwarding goroutine upon exit
	// pending is true while the registration waits to be replayed onto the current
	// capability. That capability does not have it.
	pending bool
}

func newTriggerRegistrationManager(lggr logger.Logger, timings replaceTimings) *triggerRegistrationManager {
	return &triggerRegistrationManager{
		lggr:    lggr,
		regs:    make(map[string]*triggerRegistration),
		timings: timings,
	}
}

func (m *triggerRegistrationManager) register(ctx context.Context, underlying capabilities.TriggerExecutable, req capabilities.TriggerRegistrationRequest) (<-chan capabilities.TriggerResponse, error) {
	in, err := underlying.RegisterTrigger(ctx, req)
	if err != nil {
		// During migration of the nodes to support trigger registration messages it is possible that the registration status
		// cannot be determined as the remote node may not yet support registration messages.  In this case, to be backwards
		// compatible, we optimistically assume the registration succeeded and return a channel, this matches legacy behaviour.
		if errors.Is(err, capabilities.ErrUnableToDetermineRegistrationStatus) {
			return m.registered(req, in), err
		}

		return nil, err
	}
	return m.registered(req, in), nil
}

func (m *triggerRegistrationManager) registered(req capabilities.TriggerRegistrationRequest, in <-chan capabilities.TriggerResponse) chan capabilities.TriggerResponse {
	outCh := m.upsertRegistration(req, nil, in)
	m.regs[req.TriggerID].pending = false
	return outCh
}

func (m *triggerRegistrationManager) unregister(ctx context.Context, underlying capabilities.TriggerExecutable, req capabilities.TriggerRegistrationRequest) error {
	reg, ok := m.regs[req.TriggerID]
	pending := ok && reg.pending
	m.forget(req.TriggerID)
	if pending {
		// The capability does not have it, so there is nothing to unregister there.
		return nil
	}
	return underlying.UnregisterTrigger(ctx, req)
}

// forget drops a registration without a call into the capability.
func (m *triggerRegistrationManager) forget(triggerID string) {
	reg, ok := m.regs[triggerID]
	if !ok {
		return
	}
	if reg.cancel != nil {
		reg.cancel()
		<-reg.done
	}
	if reg.outCh != nil {
		close(reg.outCh)
	}
	delete(m.regs, triggerID)
}

func (m *triggerRegistrationManager) upsertRegistration(req capabilities.TriggerRegistrationRequest, outCh chan capabilities.TriggerResponse, in <-chan capabilities.TriggerResponse) chan capabilities.TriggerResponse {
	registrationID := req.TriggerID // Engine sets it to (workflowID, triggerIndex)
	regInMap, ok := m.regs[registrationID]
	if !ok {
		if outCh == nil {
			outCh = make(chan capabilities.TriggerResponse)
		}
		regInMap = &triggerRegistration{
			request: req,
			outCh:   outCh,
		}
		m.regs[registrationID] = regInMap
	} else {
		regInMap.request = req
		if outCh != nil {
			regInMap.outCh = outCh
		}
		if regInMap.cancel != nil {
			regInMap.cancel() // shuts down the previous forwarding goroutine
			<-regInMap.done
			regInMap.cancel = nil
			regInMap.done = nil
		}
	}
	if in != nil {
		ctxForward, cancel := context.WithCancel(context.Background())
		regInMap.cancel = cancel
		regInMap.done = make(chan struct{})
		go forwardTriggerResponses(ctxForward, in, regInMap.outCh, func() { close(regInMap.done) })
	}
	return regInMap.outCh
}

// rebind points the cached registrations at a new underlying capability, or at none.
//
// The caller holds lock, and rebind releases it. The registrations are replayed onto the
// new capability in the background, so that adding a capability does not take longer the
// more registrations it inherits. The replay takes lock for one registration at a time, so
// a registration change waits for one call into the capability at most. A registration
// that fails is tried again, until it succeeds, is unregistered, or the capability is
// replaced in turn.
//
// scope returns the current scope of the calls into newUnderlying.
func (m *triggerRegistrationManager) rebind(lock ctxMutex, scope func() *callScope, newUnderlying capabilities.TriggerExecutable) {
	m.generation++
	if m.stopReplay != nil {
		m.stopReplay()
		m.stopReplay = nil
	}
	for _, reg := range m.regs {
		_ = m.upsertRegistration(reg.request, reg.outCh, nil) // stops forwarding from the previous capability
		reg.pending = newUnderlying != nil
	}
	if newUnderlying == nil || len(m.regs) == 0 {
		lock.unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.stopReplay = cancel
	generation := m.generation
	lock.unlock()
	m.replays.Go(func() {
		defer cancel()
		m.replay(ctx, lock, scope, generation, newUnderlying)
	})
}

// replay registers the pending registrations on newUnderlying. ctx ends when the replay
// must stop.
func (m *triggerRegistrationManager) replay(ctx context.Context, lock ctxMutex, scope func() *callScope, generation uint64, newUnderlying capabilities.TriggerExecutable) {
	rebound := 0
	delay := m.timings.replayRetry
	for {
		done, failed, stopped := m.replayPending(ctx, lock, scope, generation, newUnderlying)
		rebound += done
		if stopped {
			m.lggr.Warnw("stopped rebinding trigger registrations: the capability was replaced again", "rebound", rebound)
			return
		}
		if failed == 0 {
			m.lggr.Infow("trigger registrations rebound", "rebound", rebound)
			return
		}
		m.lggr.Errorw("trigger registrations not rebound, they are tried again", "failed", failed, "rebound", rebound, "retryIn", delay)
		select {
		case <-ctx.Done():
			m.lggr.Warnw("stopped rebinding trigger registrations: the capability was replaced again", "rebound", rebound)
			return
		case <-time.After(delay):
		}
		delay = min(2*delay, maxReplayRetryDelay)
	}
}

// replayPending makes one attempt for each pending registration. stopped is true when
// the replay must not go on.
func (m *triggerRegistrationManager) replayPending(ctx context.Context, lock ctxMutex, scope func() *callScope, generation uint64, newUnderlying capabilities.TriggerExecutable) (done, failed int, stopped bool) {
	if err := lock.lock(ctx); err != nil {
		return 0, 0, true
	}
	ids := slices.Sorted(maps.Keys(m.regs))
	lock.unlock()

	for _, id := range ids {
		if err := lock.lock(ctx); err != nil {
			return done, failed, true
		}
		// The lock can be taken although ctx has ended.
		if m.generation != generation {
			lock.unlock()
			return done, failed, true
		}
		reg, ok := m.regs[id]
		if !ok || !reg.pending {
			lock.unlock()
			continue
		}
		callCtx, cancel := scope().bind(ctx)
		callCtx, cancelTimeout := context.WithTimeout(callCtx, m.timings.replay)
		in, err := newUnderlying.RegisterTrigger(callCtx, reg.request)
		cancelTimeout()
		cancel()
		// For ErrUnableToDetermineRegistrationStatus see register.
		if err != nil && !errors.Is(err, capabilities.ErrUnableToDetermineRegistrationStatus) {
			// The user cannot be told: the registration call has returned long ago.
			m.lggr.Errorw("failed to rebind trigger registration", "triggerID", id, "err", err)
			failed++
		} else {
			m.lggr.Debugw("rebind trigger registration", "triggerID", id)
			_ = m.upsertRegistration(reg.request, reg.outCh, in) // user already has this channel
			reg.pending = false
			done++
		}
		lock.unlock()
	}
	return done, failed, false
}

func forwardTriggerResponses(ctx context.Context, in <-chan capabilities.TriggerResponse, out chan<- capabilities.TriggerResponse, done func()) {
	defer done()
	for {
		select {
		case <-ctx.Done():
			return
		case resp, ok := <-in:
			if !ok {
				return
			}
			select {
			case <-ctx.Done():
				return
			case out <- resp:
			}
		}
	}
}
