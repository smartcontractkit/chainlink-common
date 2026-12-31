package registry

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-common/pkg/capabilities"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"
)

type hangingTrigger struct {
	capabilities.CapabilityInfo
	capabilities.TriggerCapability
	entered chan struct{}
}

func newHangingTrigger(id string) *hangingTrigger {
	return &hangingTrigger{
		CapabilityInfo: capabilities.MustNewCapabilityInfo(id, capabilities.CapabilityTypeTrigger, "hangs until its context ends"),
		entered:        make(chan struct{}, 8),
	}
}

func (h *hangingTrigger) Info(context.Context) (capabilities.CapabilityInfo, error) {
	return h.CapabilityInfo, nil
}

func (h *hangingTrigger) RegisterTrigger(ctx context.Context, _ capabilities.TriggerRegistrationRequest) (<-chan capabilities.TriggerResponse, error) {
	h.entered <- struct{}{}
	<-ctx.Done()
	return nil, ctx.Err()
}

type quickTrigger struct {
	capabilities.CapabilityInfo
	capabilities.TriggerCapability
}

func (q *quickTrigger) Info(context.Context) (capabilities.CapabilityInfo, error) {
	return q.CapabilityInfo, nil
}

func within(d time.Duration, f func()) bool {
	done := make(chan struct{})
	go func() { f(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}

func TestRebind_DeadlineCoversWholeReplay(t *testing.T) {
	old := rebindTimeout
	rebindTimeout = 300 * time.Millisecond
	defer func() { rebindTimeout = old }()

	m := newTriggerRegistrationManager(logger.Nop())
	for _, id := range []string{"a", "b", "c"} {
		m.regs[id] = &triggerRegistration{request: capabilities.TriggerRegistrationRequest{TriggerID: id}, outCh: make(chan capabilities.TriggerResponse)}
	}

	start := time.Now()
	m.rebind(newHangingTrigger("hang@1.0.0"))
	// a per-registration timeout would take ~900ms here
	assert.Less(t, time.Since(start), 700*time.Millisecond)
}

// A registration stuck on a dead plugin holds the wrapper's lock. That must only affect that capability,
// not the registry as a whole.
func TestRegistry_StuckRegistrationDoesNotFreezeRegistry(t *testing.T) {
	r := NewBaseRegistry(logger.Nop())
	ctx := context.Background()

	stuck := newHangingTrigger("stuck@1.0.0")
	require.NoError(t, r.Add(ctx, stuck))
	other := &quickTrigger{CapabilityInfo: capabilities.MustNewCapabilityInfo("other@1.0.0", capabilities.CapabilityTypeTrigger, "other")}
	require.NoError(t, r.Add(ctx, other))

	tc, err := r.GetTrigger(ctx, "stuck@1.0.0")
	require.NoError(t, err)
	regCtx, cancel := context.WithCancel(ctx)
	regDone := make(chan struct{})
	go func() {
		defer close(regDone)
		_, _ = tc.RegisterTrigger(regCtx, capabilities.TriggerRegistrationRequest{TriggerID: "t"})
	}()
	<-stuck.entered

	// the plugin relaunches and re-adds itself: blocks on the stuck wrapper
	addDone := make(chan error, 1)
	go func() { addDone <- r.Add(ctx, newHangingTrigger("stuck@1.0.0")) }()
	removeDone := make(chan error, 1)
	go func() { removeDone <- r.Remove(ctx, "stuck@1.0.0") }()
	time.Sleep(100 * time.Millisecond)

	assert.True(t, within(2*time.Second, func() { _, _ = r.List(ctx) }), "List frozen")
	assert.True(t, within(2*time.Second, func() { _, err := r.Get(ctx, "other@1.0.0"); assert.NoError(t, err) }), "Get frozen")
	assert.True(t, within(2*time.Second, func() {
		assert.NoError(t, r.Add(ctx, &quickTrigger{CapabilityInfo: capabilities.MustNewCapabilityInfo("new@1.0.0", capabilities.CapabilityTypeTrigger, "new")}))
	}), "Add of an unrelated capability frozen")

	cancel()
	<-regDone
	for _, ch := range []chan error{addDone, removeDone} {
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal("Add/Remove did not complete once the stuck registration was released")
		}
	}
}
