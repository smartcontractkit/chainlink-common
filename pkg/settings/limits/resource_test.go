package limits

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/smartcontractkit/chainlink-common/pkg/config"
	"github.com/smartcontractkit/chainlink-common/pkg/contexts"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"
	"github.com/smartcontractkit/chainlink-common/pkg/settings"
)

func ExampleResourcePoolLimiter_Wait() {
	ctx := context.Background()
	limiter := GlobalResourcePoolLimiter[int](5)
	ch := make(chan struct{})
	go func() { // Do 2s of work with all 5 resources
		free, err := limiter.Wait(ctx, 5)
		if err != nil {
			log.Fatalf("Failed to get resources: %v", err)
		}
		defer free()
		close(ch)
		time.Sleep(2 * time.Second)
	}()
	<-ch
	start := time.Now()
	// Blocks until goroutine frees resources
	free, err := limiter.Wait(ctx, 1)
	defer free()
	elapsed := time.Since(start)
	if err != nil {
		log.Fatalf("Failed to get resources: %v", err)
	}
	fmt.Printf("Got resources after waiting: ~%s\n", elapsed.Round(time.Second))

	// Output:
	// Got resources after waiting: ~2s
}

func ExampleResourceLimiter_Use() {
	ctx := context.Background()
	limiter := GlobalResourcePoolLimiter[int](5)
	free, err := limiter.Wait(ctx, 5)
	if err != nil {
		log.Fatalf("Failed to get resources: %v", err)
	}
	defer free()

	// Returns immediately
	err = limiter.Use(ctx, 1)
	if err != nil {
		if errors.Is(err, ErrorResourceLimited[int]{}) {
			fmt.Printf("Try failed: %v\n", err)
			return
		}
		log.Fatalf("Failed to get resources: %v", err)
	}
	defer limiter.Free(ctx, 1)

	// Output:
	// Try failed: resource limited: cannot use 1, already using 5/5
}

func ExampleMultiResourcePoolLimiter() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ctx = contexts.WithCRE(ctx, contexts.CRE{Org: "org-id", Owner: "owner-id", Workflow: "workflow-id"})
	global := GlobalResourcePoolLimiter[int](100)
	freeGlobal, err := global.Wait(ctx, 95)
	if err != nil {
		log.Fatal(err)
	}
	org := OrgResourcePoolLimiter[int](50)
	freeOrg, err := org.Wait(ctx, 45)
	if err != nil {
		log.Fatal(err)
	}
	user := OwnerResourcePoolLimiter[int](20)
	freeUser, err := user.Wait(ctx, 15)
	if err != nil {
		log.Fatal(err)
	}
	workflow := WorkflowResourcePoolLimiter[int](10)
	freeWorkflow, err := workflow.Wait(ctx, 5)
	if err != nil {
		log.Fatal(err)
	}
	multi := MultiResourcePoolLimiter[int]{global, org, user, workflow}
	tryWork := func() error {
		err := multi.Use(ctx, 10)
		if err != nil {
			return err
		}
		return multi.Free(ctx, 10)
	}

	fmt.Println(tryWork())
	freeGlobal()
	fmt.Println(tryWork())
	freeOrg()
	fmt.Println(tryWork())
	freeUser()
	fmt.Println(tryWork())
	freeWorkflow()
	fmt.Println(tryWork())
	free, err := multi.Wait(ctx, 10)
	if err != nil {
		log.Fatal(err)
	}
	free()
	// Output:
	// resource limited: cannot use 10, already using 95/100
	// resource limited for org[org-id]: cannot use 10, already using 45/50
	// resource limited for owner[owner-id]: cannot use 10, already using 15/20
	// resource limited for workflow[workflow-id]: cannot use 10, already using 5/10
	// <nil>
}

func TestMakeResourcePoolLimiter_Update(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	getter := NewGetter(t)
	getter.On("GetScoped", mock.Anything, settings.ScopeGlobal, "foo").Return("10", nil).Twice()
	f := Factory{Settings: getter}
	s := settings.Size(1)
	s.Key = "foo"
	rl, err := MakeResourcePoolLimiter(f, s)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, rl.Close()) })

	// validate
	a, err := rl.Available(ctx)
	require.NoError(t, err)
	assert.Equal(t, config.Size(10), a)
	assert.Error(t, rl.Use(ctx, 11))
	// update
	getter.On("GetScoped", mock.Anything, settings.ScopeGlobal, "foo").Return("20", nil).Twice()
	// re-validate
	a, err = rl.Available(ctx)
	require.NoError(t, err)
	assert.Equal(t, config.Size(20), a)
	assert.NoError(t, rl.Use(ctx, 11))
}

func TestMakeResourcePoolLimiter(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		scope settings.Scope
		cre   contexts.CRE
	}{
		{settings.ScopeGlobal, contexts.CRE{}},
		{settings.ScopeWorkflow, contexts.CRE{Workflow: "wf-id"}},
	} {
		t.Run(tt.scope.String(), func(t *testing.T) {
			t.Parallel()
			mc := newMetricsChecker(t)
			f := Factory{Meter: mc.Meter(t.Name())}

			limit := settings.Size(42)
			limit.Key = "foo.bar"
			limit.Scope = tt.scope
			rl, err := MakeResourcePoolLimiter(f, limit)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, rl.Close()) })

			ctx := t.Context()
			ctx = contexts.WithCRE(ctx, tt.cre)

			require.NoError(t, rl.Use(ctx, 1))
			require.NoError(t, rl.Use(ctx, 40))
			require.NoError(t, rl.Use(ctx, 1))
			require.Error(t, rl.Use(ctx, 1))
			require.NoError(t, rl.Free(ctx, 42))

			require.NoError(t, rl.Use(ctx, 42))
			require.NoError(t, rl.Free(ctx, 42))

			require.NoError(t, func(ctx context.Context) (err error) {
				ctx, cancel := context.WithTimeout(ctx, time.Second)
				defer cancel()
				_, err = rl.Wait(ctx, 42)
				return err
			}(ctx))

			ms := mc.lastResourceFirstScopeMetric(t)
			redactHistogramVals[int64](t, ms, "resource.foo.bar.amount")
			redactHistogramVals[int64](t, ms, "resource.foo.bar.denied")
			redactHistogramVals[float64](t, ms, "resource.foo.bar.block_time")
			attrs := attribute.NewSet(kvsFromScope(ctx, tt.scope)...)
			require.Equal(t, metrics{
				metricdata.Metrics{
					Name: "resource.foo.bar.limit",
					Unit: "By",
					Data: metricdata.Gauge[int64]{
						DataPoints: []metricdata.DataPoint[int64]{
							{Attributes: attrs, Value: 42}},
					},
				},
				metricdata.Metrics{
					Name: "resource.foo.bar.usage",
					Unit: "By",
					Data: metricdata.Gauge[int64]{
						DataPoints: []metricdata.DataPoint[int64]{
							{Attributes: attrs, Value: 42}},
					},
				},
				metricdata.Metrics{
					Name: "resource.foo.bar.block_time",
					Unit: "By",
					Data: metricdata.Histogram[float64]{
						DataPoints: []metricdata.HistogramDataPoint[float64]{
							{
								Attributes:   attrs,
								Count:        0x5,
								Bounds:       []float64{0, 5, 10, 25, 50, 75, 100, 250, 500, 750, 1000, 2500, 5000, 7500, 10000},
								BucketCounts: []uint64{0, 5, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
							},
						},
						Temporality: metricdata.CumulativeTemporality},
				},
				{
					Name: "resource.foo.bar.amount",
					Unit: "By",
					Data: metricdata.Histogram[int64]{
						DataPoints: []metricdata.HistogramDataPoint[int64]{
							{
								Attributes:   attrs,
								Count:        5,
								Bounds:       []float64{0, 5, 10, 25, 50, 75, 100, 250, 500, 750, 1000, 2500, 5000, 7500, 10000},
								BucketCounts: []uint64{0, 2, 0, 0, 3, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
							},
						},
						Temporality: metricdata.CumulativeTemporality,
					},
				},
				{
					Name: "resource.foo.bar.denied",
					Unit: "By",
					Data: metricdata.Histogram[int64]{
						DataPoints: []metricdata.HistogramDataPoint[int64]{
							{
								Attributes:   attrs,
								Count:        1,
								Bounds:       []float64{0, 5, 10, 25, 50, 75, 100, 250, 500, 750, 1000, 2500, 5000, 7500, 10000},
								BucketCounts: []uint64{0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
							},
						},
						Temporality: metricdata.CumulativeTemporality,
					},
				},
			}, ms)
		})
	}
}

func TestOwnerResourcePoolLimiter(t *testing.T) {
	ctx1 := contexts.WithCRE(t.Context(), contexts.CRE{Owner: "foo"})
	ctx2 := contexts.WithCRE(t.Context(), contexts.CRE{Owner: "bar"})
	l := OwnerResourcePoolLimiter(1)
	require.NoError(t, l.Use(ctx1, 1))
	t.Cleanup(func() {
		assert.NoError(t, l.Free(ctx1, 1))
	})
	var err ErrorResourceLimited[int]
	if assert.ErrorAs(t, l.Use(ctx1, 1), &err) {
		assert.Empty(t, err.Key)
		assert.Equal(t, settings.ScopeOwner, err.Scope)
		assert.Equal(t, "foo", err.Tenant)
		assert.Equal(t, 1, err.Used)
		assert.Equal(t, 1, err.Limit)
		assert.Equal(t, 1, err.Amount)
	}
	require.NoError(t, l.Use(ctx2, 1))
	t.Cleanup(func() {
		assert.NoError(t, l.Free(ctx2, 1))
	})
	require.Error(t, l.Use(ctx2, 1))
}

func Test_newScopedResourcePoolLimiterFromFactory(t *testing.T) {
	ctx1 := contexts.WithCRE(t.Context(), contexts.CRE{Owner: "foo"})
	ctx2 := contexts.WithCRE(t.Context(), contexts.CRE{Owner: "bar"})
	limit := settings.Int(1)
	limit.Scope = settings.ScopeOwner
	l, err := newScopedResourcePoolLimiterFromFactory(Factory{}, limit)
	require.NoError(t, err)
	require.NoError(t, l.Use(ctx1, 1))
	t.Cleanup(func() {
		assert.NoError(t, l.Free(ctx1, 1))
	})
	var errLimited ErrorResourceLimited[int]
	if assert.ErrorAs(t, l.Use(ctx1, 1), &errLimited) {
		t.Log(errLimited)
		assert.Empty(t, errLimited.Key)
		assert.Equal(t, settings.ScopeOwner, errLimited.Scope)
		assert.Equal(t, "foo", errLimited.Tenant)
		assert.Equal(t, 1, errLimited.Used)
		assert.Equal(t, 1, errLimited.Limit)
		assert.Equal(t, 1, errLimited.Amount)
	}
	require.NoError(t, l.Use(ctx2, 1))
	t.Cleanup(func() {
		assert.NoError(t, l.Free(ctx2, 1))
	})
	require.Error(t, l.Use(ctx2, 1))
}

// TestResourcePoolLimiter_WaitOrderPreserved confirms that ResourcePoolLimiter
// preserves FIFO ordering when multiple goroutines are waiting.
func TestResourcePoolLimiter_WaitOrderPreserved(t *testing.T) {
	const numWaiters = 10

	ctx := context.Background()
	limiter := newUnscopedResourcePoolLimiter(1)

	// Channel to signal when each waiter has been enqueued
	enqueued := make(chan struct{}, numWaiters)
	limiter.setOnEnqueue(func() {
		enqueued <- struct{}{}
	})

	// Acquire the single resource first
	free, err := limiter.Wait(ctx, 1)
	require.NoError(t, err)

	// Track the order in which waiters acquired resources
	acquiredOrder := make(chan int, numWaiters)

	// Start multiple waiters sequentially, waiting for each to be enqueued before starting the next
	for i := range numWaiters {
		waiterID := i
		go func() {
			f, err := limiter.Wait(ctx, 1)
			if err != nil {
				return
			}
			acquiredOrder <- waiterID
			f()
		}()
		// Wait for this waiter to be enqueued before starting the next
		<-enqueued
	}

	// All waiters are now in the queue in order 0, 1, 2, ... numWaiters-1
	// Release the resource - this should wake up waiters in FIFO order
	free()

	// Collect the order in which waiters acquired the resource
	acquired := make([]int, 0, numWaiters)
	for range numWaiters {
		select {
		case id := <-acquiredOrder:
			acquired = append(acquired, id)
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for waiter to acquire resource")
		}
	}

	// Verify FIFO order is preserved
	for i, id := range acquired {
		require.Equalf(t, i, id, "expected waiter %d at position %d, got %d (acquired order: %v)", i, i, id, acquired)
	}
}

// TestResourcePoolLimiter_ContextCancellation tests that context cancellation
// properly removes waiters from the queue without breaking FIFO order.
func TestResourcePoolLimiter_ContextCancellation(t *testing.T) {
	ctx := context.Background()
	limiter := newUnscopedResourcePoolLimiter(1)

	// Channel to signal when each waiter has been enqueued
	enqueued := make(chan struct{}, 5)
	limiter.setOnEnqueue(func() {
		enqueued <- struct{}{}
	})

	// Acquire the single resource
	free, err := limiter.Wait(ctx, 1)
	require.NoError(t, err)

	// Start 5 waiters, but cancel the middle one
	results := make(chan struct {
		id  int
		err error
	}, 5)

	var ctxs []context.Context
	var cancels []context.CancelFunc
	for range 5 {
		c, cancel := context.WithCancel(ctx)
		ctxs = append(ctxs, c)
		cancels = append(cancels, cancel)
	}

	// Start waiters sequentially, waiting for each to be enqueued
	for i := range 5 {
		waiterID := i
		go func() {
			f, err := limiter.Wait(ctxs[waiterID], 1)
			if err != nil {
				results <- struct {
					id  int
					err error
				}{waiterID, err}
				return
			}
			results <- struct {
				id  int
				err error
			}{waiterID, nil}
			f()
		}()
		// Wait for this waiter to be enqueued
		<-enqueued
	}

	// All 5 waiters are now in the queue in order 0, 1, 2, 3, 4
	// Cancel waiter 2 (middle of the queue) and wait for the cancellation result
	cancels[2]()
	cancelResult := <-results
	require.Equal(t, 2, cancelResult.id)
	require.Error(t, cancelResult.err)

	// Release the resource - remaining waiters should acquire in FIFO order
	free()

	// Collect remaining results
	var acquiredIDs []int
	for range 4 {
		select {
		case r := <-results:
			require.NoError(t, r.err)
			acquiredIDs = append(acquiredIDs, r.id)
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for results")
		}
	}

	// Remaining waiters should acquire in order: 0, 1, 3, 4
	assert.Equal(t, []int{0, 1, 3, 4}, acquiredIDs, "waiters should acquire in FIFO order, skipping cancelled")
}

// TestResourcePoolLimiter_BasicUsage tests basic Use/Free functionality.
func TestResourcePoolLimiter_BasicUsage(t *testing.T) {
	ctx := context.Background()
	limiter := GlobalResourcePoolLimiter(5)

	// Use should work
	require.NoError(t, limiter.Use(ctx, 3))

	// Available should report 2
	avail, err := limiter.Available(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, avail)

	// Using more than available should fail
	err = limiter.Use(ctx, 3)
	require.Error(t, err)
	var limitErr ErrorResourceLimited[int]
	require.ErrorAs(t, err, &limitErr)
	assert.Equal(t, 3, limitErr.Used)
	assert.Equal(t, 5, limitErr.Limit)
	assert.Equal(t, 3, limitErr.Amount)

	// Free should work
	require.NoError(t, limiter.Free(ctx, 3))

	// Now should have 5 available
	avail, err = limiter.Available(ctx)
	require.NoError(t, err)
	assert.Equal(t, 5, avail)
}

// TestResourcePoolLimiter_LimitFlapToZeroDoesNotDeadlock verifies that a waiter
// is woken up when the limit is reduced to zero and then increased again.
func TestResourcePoolLimiter_LimitFlapToZeroDoesNotDeadlock(t *testing.T) {
	t.Parallel()

	var limit atomic.Int64
	limit.Store(1)

	limiter := newUnscopedResourcePoolLimiter(1)
	limiter.getLimitFn = func(context.Context) (int, error) {
		return int(limit.Load()), nil
	}
	go limiter.updateLoop(t.Context())
	t.Cleanup(func() { assert.NoError(t, limiter.Close()) })

	ctx := t.Context()

	// Consume the single available resource to force the next waiter to enqueue.
	freeFirst, err := limiter.Wait(ctx, 1)
	require.NoError(t, err)

	enqueued := make(chan struct{}, 1)
	limiter.setOnEnqueue(func() { enqueued <- struct{}{} })

	waitErr := make(chan error, 1)
	go func() {
		_, err := limiter.Wait(t.Context(), 1)
		waitErr <- err
	}()

	// Ensure the waiter is queued before mutating the limit.
	<-enqueued

	// Drop the limit to zero, then free the first resource. The queued waiter
	// remains blocked because tryWakeWaiters sees a zero limit.
	limit.Store(0)
	freeFirst()

	// Raise the limit again; the queued waiter should be woken by the update.
	limit.Store(1)

	select {
	case err := <-waitErr:
		require.NoError(t, err)
		// release to avoid affecting subsequent waits
		_ = limiter.Free(ctx, 1)
	case <-time.After(pollPeriod * 3):
		t.Fatal("waiter did not return after limit flap")
	}
}

// setOnEnqueue sets a callback that is invoked each time a waiter is added to the queue.
// The callback is called with the mutex held. Used for testing to synchronize without sleeps.
func (u *resourcePoolUsage[N]) setOnEnqueue(fn func()) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.onEnqueue = fn
}

// TestMaxVal asserts that maxVal returns the largest value of every kind Number allows,
// including a named type such as time.Duration.
func TestMaxVal(t *testing.T) {
	t.Parallel()

	t.Run("int", func(t *testing.T) { requireMaxVal(t, int(math.MaxInt)) })
	t.Run("int8", func(t *testing.T) { requireMaxVal(t, int8(math.MaxInt8)) })
	t.Run("int16", func(t *testing.T) { requireMaxVal(t, int16(math.MaxInt16)) })
	t.Run("int32", func(t *testing.T) { requireMaxVal(t, int32(math.MaxInt32)) })
	t.Run("int64", func(t *testing.T) { requireMaxVal(t, int64(math.MaxInt64)) })
	t.Run("uint", func(t *testing.T) { requireMaxVal(t, uint(math.MaxUint)) })
	t.Run("uint8", func(t *testing.T) { requireMaxVal(t, uint8(math.MaxUint8)) })
	t.Run("uint16", func(t *testing.T) { requireMaxVal(t, uint16(math.MaxUint16)) })
	t.Run("uint32", func(t *testing.T) { requireMaxVal(t, uint32(math.MaxUint32)) })
	t.Run("uint64", func(t *testing.T) { requireMaxVal(t, uint64(math.MaxUint64)) })
	t.Run("uintptr", func(t *testing.T) { requireMaxVal(t, ^uintptr(0)) })
	t.Run("float32", func(t *testing.T) { requireMaxVal(t, float32(math.MaxFloat32)) })
	t.Run("float64", func(t *testing.T) { requireMaxVal(t, float64(math.MaxFloat64)) })
	t.Run("time.Duration", func(t *testing.T) { requireMaxVal(t, time.Duration(math.MaxInt64)) })
}

func requireMaxVal[N Number](t *testing.T, want N) {
	t.Helper()
	got, err := maxVal[N]()
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

// TestResourcePoolLimiter_OptionalScopeMissingTenant asserts that a pool whose scope does not
// require a tenant fails open when the tenant is missing. A workflow with no org has no org
// tenant, so its org pool must report unlimited capacity and let every use through.
func TestResourcePoolLimiter_OptionalScopeMissingTenant(t *testing.T) {
	t.Parallel()
	require.False(t, settings.ScopeOrg.IsTenantRequired(), "precondition: org scope is optional")

	limit := settings.Int(1)
	limit.Scope = settings.ScopeOrg
	l, err := newScopedResourcePoolLimiterFromFactory(Factory{}, limit)
	require.NoError(t, err)
	ctx := contexts.WithCRE(t.Context(), contexts.CRE{Owner: "foo", Workflow: "bar"}) // no org

	available, err := l.Available(ctx)
	require.NoError(t, err)
	assert.Equal(t, math.MaxInt, available)

	got, err := l.Limit(ctx)
	require.NoError(t, err)
	assert.Equal(t, math.MaxInt, got)

	require.NoError(t, l.Use(ctx, 2), "an unlimited pool lets a use over the limit through")
	require.NoError(t, l.Free(ctx, 2))
	free, err := l.Wait(ctx, 2)
	require.NoError(t, err)
	free()
}

type funcGetter func(ctx context.Context, scope settings.Scope, key string) (string, error)

func (f funcGetter) GetScoped(ctx context.Context, scope settings.Scope, key string) (string, error) {
	return f(ctx, scope, key)
}

// TestScopedResourcePoolLimiter_WakeWaitersUsesConfiguredLimit asserts that queued waiters are admitted
// against the configured limit rather than the compiled default.
func TestScopedResourcePoolLimiter_WakeWaitersUsesConfiguredLimit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		toml string
	}{
		{"global", "[global.PerOwner]\nWorkflowExecutionConcurrencyLimit = '10'"},
		{"owner", "[owner.abc.PerOwner]\nWorkflowExecutionConcurrencyLimit = '10'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			getter, err := settings.NewTOMLGetter([]byte(tc.toml))
			require.NoError(t, err)
			s := settings.Int(5)
			s.Key = "PerOwner.WorkflowExecutionConcurrencyLimit"
			s.Scope = settings.ScopeOwner
			l, err := MakeResourcePoolLimiter(Factory{Settings: getter, Logger: logger.Test(t)}, s)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, l.Close()) })

			ctx := contexts.WithCRE(t.Context(), contexts.CRE{Owner: "abc"})
			const limit, numWaiters = 10, 6
			frees := make([]func(), 0, limit)
			for range limit {
				free, err := l.Wait(ctx, 1)
				require.NoError(t, err)
				frees = append(frees, free)
			}

			usage, ok := l.(*scopedResourcePoolLimiter[int]).used.Load("abc")
			require.True(t, ok)
			enqueued := make(chan struct{}, numWaiters)
			usage.(*resourcePoolUsage[int]).setOnEnqueue(func() { enqueued <- struct{}{} })

			admitted := make(chan func(), numWaiters)
			for range numWaiters {
				go func() {
					if free, err := l.Wait(ctx, 1); err == nil {
						admitted <- free
					}
				}()
				<-enqueued
			}

			for _, free := range frees {
				free()
			}
			for i := range numWaiters {
				select {
				case free := <-admitted:
					t.Cleanup(free)
				case <-time.After(time.Second):
					t.Fatalf("only %d of %d waiters admitted under limit %d", i, numWaiters, limit)
				}
			}
		})
	}
}

// TestScopedResourcePoolLimiter_LimitUpdateWakesWaiters asserts that raising a tenant's limit admits queued
// waiters without any resources being freed.
func TestScopedResourcePoolLimiter_LimitUpdateWakesWaiters(t *testing.T) {
	t.Parallel()
	var limit atomic.Int64
	limit.Store(1)
	getter := funcGetter(func(ctx context.Context, scope settings.Scope, key string) (string, error) {
		if settings.ScopeOwner.Value(ctx) == "" {
			return "", errors.New("missing owner")
		}
		return fmt.Sprint(limit.Load()), nil
	})
	s := settings.Int(1)
	s.Key = "PerOwner.WorkflowExecutionConcurrencyLimit"
	s.Scope = settings.ScopeOwner
	l, err := MakeResourcePoolLimiter(Factory{Settings: getter, Logger: logger.Test(t)}, s)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, l.Close()) })

	ctx := contexts.WithCRE(t.Context(), contexts.CRE{Owner: "abc"})
	free, err := l.Wait(ctx, 1)
	require.NoError(t, err)
	t.Cleanup(free)

	usage, ok := l.(*scopedResourcePoolLimiter[int]).used.Load("abc")
	require.True(t, ok)
	enqueued := make(chan struct{}, 1)
	usage.(*resourcePoolUsage[int]).setOnEnqueue(func() { enqueued <- struct{}{} })

	admitted := make(chan func(), 1)
	go func() {
		if free, err := l.Wait(ctx, 1); err == nil {
			admitted <- free
		}
	}()
	<-enqueued

	limit.Store(2)
	select {
	case free := <-admitted:
		t.Cleanup(free)
	case <-time.After(pollPeriod * 3):
		t.Fatal("queued waiter not admitted after limit was raised")
	}
}

// TestScopedResourcePoolLimiter_StaleLookupDoesNotOverwriteUpdate asserts that a limit lookup which started
// before an update cannot overwrite the updated limit once it completes.
func TestScopedResourcePoolLimiter_StaleLookupDoesNotOverwriteUpdate(t *testing.T) {
	t.Parallel()
	var limit atomic.Int64
	limit.Store(2)
	var stall atomic.Pointer[chan struct{}]
	stalled := make(chan struct{})
	getter := funcGetter(func(ctx context.Context, scope settings.Scope, key string) (string, error) {
		v := limit.Load()
		if release := stall.Swap(nil); release != nil {
			close(stalled)
			<-*release
		}
		return fmt.Sprint(v), nil
	})
	s := settings.Int(1)
	s.Key = "PerOwner.WorkflowExecutionConcurrencyLimit"
	s.Scope = settings.ScopeOwner
	l, err := MakeResourcePoolLimiter(Factory{Settings: getter, Logger: logger.Test(t)}, s)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, l.Close()) })

	ctx := contexts.WithCRE(t.Context(), contexts.CRE{Owner: "abc"})
	free1, err := l.Wait(ctx, 1)
	require.NoError(t, err)
	free2, err := l.Wait(ctx, 1)
	require.NoError(t, err)

	usage, ok := l.(*scopedResourcePoolLimiter[int]).used.Load("abc")
	require.True(t, ok)
	enqueued := make(chan struct{}, 1)
	usage.(*resourcePoolUsage[int]).setOnEnqueue(func() { enqueued <- struct{}{} })
	admitted := make(chan func(), 1)
	go func() {
		if free, err := l.Wait(ctx, 1); err == nil {
			admitted <- free
		}
	}()
	<-enqueued

	// Stall a lookup after it reads 2, then lower the limit to 1 and apply the update.
	release := make(chan struct{})
	stall.Store(&release)
	availableDone := make(chan struct{})
	go func() {
		_, _ = l.Available(ctx)
		close(availableDone)
	}()
	<-stalled
	limit.Store(1)
	updateDone := make(chan struct{})
	go func() {
		usage.(*resourcePoolUsage[int]).onLimitUpdate(ctx)
		close(updateDone)
	}()
	time.Sleep(50 * time.Millisecond) // let the update race ahead of the stalled lookup, if it can
	close(release)
	<-availableDone
	<-updateDone

	free1()
	select {
	case free := <-admitted:
		free()
		t.Fatal("waiter admitted above the updated limit")
	case <-time.After(100 * time.Millisecond):
	}
	free2()
	select {
	case free := <-admitted:
		free()
	case <-time.After(time.Second):
		t.Fatal("waiter not admitted after freeing all resources")
	}
}
