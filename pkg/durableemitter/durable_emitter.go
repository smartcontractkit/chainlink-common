package durableemitter

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/protobuf/proto"

	"github.com/smartcontractkit/chainlink-common/pkg/beholder"
	"github.com/smartcontractkit/chainlink-common/pkg/chipingress"
	chipingressbatch "github.com/smartcontractkit/chainlink-common/pkg/chipingress/batch"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"
	"github.com/smartcontractkit/chainlink-common/pkg/services"
)

// BatchEmitter is the transport interface DurableEmitter delegates to for
// batched delivery of CloudEvents to Chip Ingress.
//
// *batch.Client from pkg/chipingress/batch satisfies this interface and
// handles seqnum stamping, gRPC size splitting, concurrency limiting, and
// graceful shutdown with a configurable timeout.
//
// The callback passed to QueueMessage is invoked once after the batch
// containing the event is sent. A nil error means the RPC succeeded; a
// non-nil error means the batch was dropped — the event remains in the DB
// and the retransmit loop will retry it.
type BatchEmitter interface {
	// QueueMessage enqueues a single CloudEvent for batched delivery.
	// Returns an error only if the internal buffer is full or the client
	// has been stopped. Callers must treat a non-nil return as a
	// drop (the event is still persisted; retransmit will retry).
	QueueMessage(event *chipingress.CloudEventPb, callback func(error)) error
	// Start begins background processing. Must be called before QueueMessage.
	Start(ctx context.Context)
	// Stop flushes any queued events, waits for all in-flight network calls
	// and callbacks to complete, then closes the underlying transport.
	Stop()
}

// Config configures the DurableEmitter behaviour.
type Config struct {
	// MaxEventBytes rejects larger serialized events at Emit, before they are stored. Zero uses DefaultMaxEventBytes.
	MaxEventBytes int
	// RetransmitInterval controls how often the retransmit loop ticks.
	RetransmitInterval time.Duration
	// RetransmitAfter is the minimum age of an event before the retransmit
	// loop considers it. This gives the batch publish path time to succeed.
	RetransmitAfter time.Duration
	// RetransmitBatchSize caps how many pending rows are listed per retransmit tick.
	RetransmitBatchSize int
	// ExpiryInterval controls how often the expiry loop ticks.
	ExpiryInterval time.Duration
	// EventTTL is the maximum age of an event before it is expired.
	EventTTL time.Duration
	// ExpiryBatchSize caps how many expired rows one expiry tick deletes per
	// statement when the store implements ExpiredPurger; the tick loops until the
	// expired backlog is drained. Zero defaults to 5000.
	ExpiryBatchSize int
	// PublishTimeout is the deadline for DB operations in delivery callbacks
	// (BatchDelete). The actual gRPC publish timeout is configured on
	// the BatchEmitter (batch.Client) directly.
	PublishTimeout time.Duration
	// DisablePruning disables the background expiry (DeleteExpired) loop.
	// Events then remain in the DB even after they age past EventTTL. Useful for
	// post-test analysis of created_at timestamps.
	DisablePruning bool
	// Hooks is optional instrumentation (load tests, profiling). Nil fields are skipped.
	// Callbacks may run from many goroutines; implementations must be thread-safe.
	Hooks *Hooks
	// TracerProvider creates the emit/deliver/retransmit/expiry spans. Nil uses
	// the global otel tracer provider (a no-op unless one is installed).
	TracerProvider trace.TracerProvider
	// Metrics enables OpenTelemetry instruments (queue, publish, store, optional process stats).
	// When non-nil, a meter must be supplied to NewDurableEmitter; nil disables instrumentation.
	Metrics *DurableEmitterMetricsConfig
	// InsertBatchSize enables write coalescing when > 0 and the store implements
	// BatchInserter. Multiple concurrent Emit() calls are grouped into a single
	// multi-row INSERT, dramatically reducing per-event transaction overhead.
	// Each coalescer worker collects up to InsertBatchSize payloads before flushing.
	InsertBatchSize int
	// InsertBatchFlushInterval is the linger time after the first payload arrives
	// in a coalescing batch. Zero defaults to 2ms.
	InsertBatchFlushInterval time.Duration
	// InsertBatchWorkers is the number of concurrent batch-insert goroutines.
	// Zero defaults to 4.
	InsertBatchWorkers int
	// DeleteBatchSize enables delete coalescing when > 0. Instead of issuing one
	// DELETE per delivered event from the delivery callback, ids are funneled to
	// background workers that collapse many ids into a single BatchDelete,
	// drastically reducing per-event DELETE/connection churn.
	// Each worker collects up to DeleteBatchSize ids before flushing.
	DeleteBatchSize int
	// DeleteBatchFlushInterval is the linger time after the first id arrives in a
	// coalescing batch before it is flushed. Zero defaults to 100ms.
	DeleteBatchFlushInterval time.Duration
	// DeleteBatchWorkers is the number of concurrent batch-delete goroutines.
	// Zero defaults to 2.
	DeleteBatchWorkers int
	// BackpressureEnabled makes Emit reject events with ErrBacklogged, without
	// persisting them, once the estimated backlog of the shared store reaches
	// MaxQueueDepth. Rejected events are lost. Requires a store implementing
	// BacklogEstimator.
	BackpressureEnabled bool
	// MaxQueueDepth is the back-pressure threshold. It is a soft limit: the backlog
	// is an estimate, and writes by other processes sharing the store are only
	// seen at each poll. Zero defaults to DefaultMaxQueueDepth.
	MaxQueueDepth int64
	// BacklogPollInterval is how often the backlog estimate is refreshed from the
	// store. Zero defaults to DefaultBacklogPollInterval.
	BacklogPollInterval time.Duration
	// DeleteFailureRetransmitBackoff pauses the retransmit loop for this long after
	// a delivery delete fails, as rows that cannot be deleted would only be re-sent.
	// Only this process's deletes count, including those of retransmitted rows.
	// Zero defaults to DefaultDeleteFailureRetransmitBackoff.
	DeleteFailureRetransmitBackoff time.Duration
}

// Hooks records delivery latency to locate pipeline bottlenecks.
type Hooks struct {
	// OnEmitInsert is called after each store.Insert in Emit (the DB write that
	// blocks the caller). elapsed covers only the INSERT; err is nil on success.
	OnEmitInsert func(elapsed time.Duration, err error)
	// OnBatchPublish is called from the delivery callback after each event's
	// batch is sent. elapsed is measured from QueueMessage call to callback
	// invocation; batchSize is always 1 (one callback per event); err is nil
	// on success.
	OnBatchPublish func(elapsed time.Duration, batchSize int, err error)
	// OnBatchDelete is called after BatchDelete following a successful delivery.
	OnBatchDelete func(elapsed time.Duration, count int)
}

// DefaultMaxEventBytes is 1 MiB, well under the batch client's 10 MiB request limit, to bound memory per event.
const DefaultMaxEventBytes = 1024 * 1024

// ErrEventTooLarge is returned by Emit for an event larger than MaxEventBytes.
var ErrEventTooLarge = errors.New("durable emitter: event exceeds max size")

// ErrBacklogged is returned by Emit while back-pressure rejects events.
var ErrBacklogged = errors.New("durable emitter: backlog exceeds max queue depth")

// Defaults for the back-pressure and retransmit backoff settings in Config.
const (
	DefaultMaxQueueDepth                  = 500_000
	DefaultBacklogPollInterval            = 5 * time.Second
	DefaultDeleteFailureRetransmitBackoff = 30 * time.Second
)

func DefaultConfig() Config {
	return Config{
		MaxEventBytes:            DefaultMaxEventBytes,
		RetransmitInterval:       5 * time.Second,
		RetransmitAfter:          10 * time.Second,
		RetransmitBatchSize:      100,
		ExpiryInterval:           1 * time.Minute,
		ExpiryBatchSize:          defaultExpiryBatchSize,
		EventTTL:                 1 * time.Hour,
		PublishTimeout:           5 * time.Second,
		InsertBatchFlushInterval: 50 * time.Millisecond,
		InsertBatchSize:          100,
		DeleteBatchSize:          100,
		DeleteBatchFlushInterval: 500 * time.Millisecond,
		DeleteBatchWorkers:       2,
		MaxQueueDepth:            DefaultMaxQueueDepth,
		// Metrics is opt-in: callers who want instrumentation must set this
		// and pass a metric.Meter to NewDurableEmitter.
		Metrics: nil,
	}
}

// DurableEmitter implements Emitter with persistence-backed delivery guarantees.
//
// Emit writes to a DurableEventStore then hands the event to the BatchEmitter
// for async delivery. The delivery callback from BatchEmitter marks the row
// delivered, which under the Postgres store deletes it outright
// (delete-on-delivery) rather than tombstoning + purging — this avoids an extra
// write and index churn per event. When the batch emitter buffer is full or the
// network is down, a retransmit loop lists stale pending rows and re-enqueues
// them through the same BatchEmitter (up to RetransmitBatchSize per tick).
//
// A separate expiry loop garbage-collects events older than EventTTL to bound
// table growth.

// insertRequest is a single Emit() caller waiting for a coalesced batch INSERT.
type insertRequest struct {
	payload []byte
	result  chan insertResult
}

type insertResult struct {
	id  int64
	err error
}

type DurableEmitter struct {
	services.Service
	eng *services.Engine

	store        DurableEventStore
	isStoreQueue bool // whether the innermost DurableEventStore is a DurableQueueObserver, since the metrics wrapper always passes a cast
	batchEmitter BatchEmitter
	// retransmitEnabled controls whether this instance runs the retransmit and
	// cleanup loops. Should be set to false when initialized inside LOOP plugins.
	retransmitEnabled bool
	cfg               Config

	metrics *durableEmitterMetrics
	tracer  trace.Tracer

	// batchInserter is non-nil when the store supports multi-row INSERTs
	// and InsertBatchSize > 0.
	batchInserter BatchInserter
	// insertCh buffers payloads for the write coalescer. Nil when batch
	// inserting is disabled.
	insertCh chan *insertRequest
	// insertShutdown stops new coalesced inserts; insertInFlight counts Emit
	// callers inside the coalesced path so stop can close(insertCh) after wait
	insertShutdown atomic.Bool
	insertInFlight atomic.Int32

	// deleteCh funnels delivered event ids to the delete coalescer. Nil when delete
	// coalescing is disabled (DeleteBatchSize <= 0). Its only producers are the
	// delivery callbacks. deleteWg tracks the deleteBatchLoop workers, which must
	// outlive d.wg so callbacks running during the batch emitter's final flush can
	// still enqueue deletes.
	//
	// batchEmitter.Stop can return at its shutdown timeout while callbacks are still
	// running, so deleteCh is closed under deleteMu and sends happen under its read
	// lock; a callback that arrives after deleteClosed leaves the event persisted.
	deleteCh     chan pendingDelete
	deleteWg     sync.WaitGroup
	deleteMu     sync.RWMutex
	deleteClosed bool

	// stopCh signals background loops to exit.
	stopCh services.StopChan
	wg     sync.WaitGroup

	// retransmit paging cursor. The retransmit loop pages through the pending
	// backlog in (created_at, id) order, advancing the cursor each tick and
	// wrapping to zero at the end, so a persistently-failing ("poison") event
	// can't monopolise the head of the list and starve everything behind it.
	// Accessed only from the single retransmit-loop goroutine — no locking.
	retransmitCursorTs time.Time
	retransmitCursorID int64

	// backlogEstimator is non-nil when back-pressure is enabled; backlogSnap is
	// then always set. backlogInflight counts admitted inserts not yet settled.
	// See estimateBacklog for how the estimate is derived.
	backlogEstimator BacklogEstimator
	backlogSnap      atomic.Pointer[backlogSnapshot]
	backlogInflight  atomic.Int64

	// deleteFailedAt is the UnixNano time of the last failed delivery delete, or 0
	// if none has failed. Successes do not clear it, so the retransmit pause always
	// runs its full window after a failure.
	deleteFailedAt atomic.Int64
}

// backlogSnapshot is one successful backlog poll. Each poll starts a new
// generation for this process's own writes; the previous one is kept because
// the store estimate may not reflect writes from just before the poll yet.
type backlogSnapshot struct {
	rows      int64 // store estimate
	cur, prev *backlogGen
}

// backlogGen counts this process's writes while a generation is current. The
// counters only grow; a generation is dropped two polls after it started.
type backlogGen struct {
	// added counts settled inserts that reached the store, including failed
	// ones: a timed-out insert may still have committed.
	added atomic.Int64
	// gone counts rows of added that have since been removed. They are gone
	// whether or not the store estimate reflects their insert.
	gone atomic.Int64
	// removed counts other rows removed by deletes and purges that started while
	// this generation was current, so after the poll that created it read the store.
	removed atomic.Int64
}

// pendingDelete is a delivered row awaiting the delete coalescer. gen is the
// generation its insert was counted in, or nil if this process did not insert it.
type pendingDelete struct {
	id  int64
	gen *backlogGen
}

// Compile-time assertion that *DurableEmitter exposes the canonical emit and
// close methods expected of an emitter.
var _ interface {
	Emit(ctx context.Context, body []byte, attrKVs ...any) error
	io.Closer
} = (*DurableEmitter)(nil)

// NewDurableEmitter constructs a DurableEmitter as a service.
//
// batchEmitter is the transport layer (typically *batch.Client from
// pkg/chipingress/batch) responsible for batched gRPC delivery, seqnum
// stamping, size splitting, and concurrency limiting.
//
// On a batch delivery failure the event is left in the DB and re-delivered by
// the DB-backed retransmit loop.
func NewDurableEmitter(
	store DurableEventStore,
	batchEmitter BatchEmitter,
	retransmitEnabled bool,
	cfg Config,
	lggr logger.Logger,
	meter metric.Meter,
) (*DurableEmitter, error) {
	if store == nil {
		return nil, errors.New("durable event store is nil")
	}
	if batchEmitter == nil {
		return nil, errors.New("batch emitter is nil")
	}
	if lggr == nil {
		return nil, errors.New("logger is nil")
	}
	bi, isStoreBatch := store.(BatchInserter)
	_, isQueue := store.(DurableQueueObserver)
	_, isEstimator := store.(BacklogEstimator)
	var m *durableEmitterMetrics
	if cfg.Metrics != nil {
		if meter == nil {
			return nil, errors.New("durable emitter metrics enabled but meter is nil")
		}
		instance := cfg.Metrics.Instance
		if instance == "" {
			instance = "plugin"
			if retransmitEnabled {
				instance = "host"
			}
		}
		var err error
		m, err = newDurableEmitterMetrics(meter, chipingressbatch.ClientNameDurableEmitter, instance)
		if err != nil {
			return nil, fmt.Errorf("durable emitter metrics: %w", err)
		}
		store = newMetricsInstrumentedStore(store, m)
	}
	tp := cfg.TracerProvider
	if tp == nil {
		tp = otel.GetTracerProvider()
	}
	svc, eng := services.NewEngine("DurableEmitter", lggr)
	d := &DurableEmitter{
		Service:           svc,
		eng:               eng,
		tracer:            tp.Tracer(tracerName),
		store:             store,
		isStoreQueue:      isQueue,
		batchEmitter:      batchEmitter,
		retransmitEnabled: retransmitEnabled,
		cfg:               cfg,
		metrics:           m,
		stopCh:            make(chan struct{}),
	}
	eng.OnStart(d.start)
	eng.OnClose(d.stop)

	if cfg.InsertBatchSize > 0 && isStoreBatch {
		d.batchInserter = bi
		chanSize := max(cfg.InsertBatchSize*200, 10_000)
		d.insertCh = make(chan *insertRequest, chanSize)
		d.eng.Infow("DurableEmitter: write coalescing enabled",
			"insertBatchSize", cfg.InsertBatchSize,
			"insertBatchWorkers", cfg.InsertBatchWorkers,
			"insertBatchFlushInterval", cfg.InsertBatchFlushInterval)
	}

	if d.cfg.MaxQueueDepth <= 0 {
		d.cfg.MaxQueueDepth = DefaultMaxQueueDepth
	}
	if d.cfg.BacklogPollInterval <= 0 {
		d.cfg.BacklogPollInterval = DefaultBacklogPollInterval
	}
	if d.cfg.DeleteFailureRetransmitBackoff <= 0 {
		d.cfg.DeleteFailureRetransmitBackoff = DefaultDeleteFailureRetransmitBackoff
	}
	if cfg.BackpressureEnabled {
		if isEstimator {
			// Asserted on the possibly metrics-wrapped store so estimates are instrumented.
			d.backlogEstimator = store.(BacklogEstimator)
			d.backlogSnap.Store(&backlogSnapshot{cur: new(backlogGen), prev: new(backlogGen)})
			d.eng.Infow("DurableEmitter: back-pressure enabled",
				"maxQueueDepth", d.cfg.MaxQueueDepth,
				"backlogPollInterval", d.cfg.BacklogPollInterval)
		} else {
			d.eng.Warn("DurableEmitter: back-pressure enabled but the store cannot estimate its backlog; ignoring")
		}
	}

	if cfg.DeleteBatchSize > 0 {
		chanSize := max(cfg.DeleteBatchSize*200, 10_000)
		d.deleteCh = make(chan pendingDelete, chanSize)
		d.eng.Infow("DurableEmitter: delete coalescing enabled",
			"deleteBatchSize", cfg.DeleteBatchSize,
			"deleteBatchWorkers", cfg.DeleteBatchWorkers,
			"deleteBatchFlushInterval", cfg.DeleteBatchFlushInterval)
	}
	return d, nil
}

// start launches the retransmit, expiry, purge, and insert-coalescing background
// loops, then starts the batch emitter transport. It is invoked by the
// services.Engine when the embedded Service is started.
func (d *DurableEmitter) start(ctx context.Context) error {
	d.batchEmitter.Start(ctx)

	insertWorkers := d.cfg.InsertBatchWorkers
	if insertWorkers <= 0 {
		insertWorkers = 4
	}
	if d.insertCh != nil {
		for i := 0; i < insertWorkers; i++ {
			d.wg.Go(d.insertBatchLoop)
		}
	}

	if d.deleteCh != nil {
		deleteWorkers := d.cfg.DeleteBatchWorkers
		if deleteWorkers <= 0 {
			deleteWorkers = 2
		}
		// deleteWg (not d.wg) so the workers keep draining while the batch
		// emitter flushes its final callbacks during stop().
		for i := 0; i < deleteWorkers; i++ {
			d.deleteWg.Go(d.deleteBatchLoop)
		}
	}

	if d.backlogEstimator != nil {
		// Seed before accepting emits so a restart into an existing backlog is covered.
		d.refreshBacklog(ctx)
		d.wg.Go(d.backlogLoop)
	}

	if d.retransmitEnabled {
		d.wg.Go(d.retransmitLoop)
		if !d.cfg.DisablePruning {
			d.wg.Go(d.expiryLoop)
		}
	}
	if d.metrics != nil && d.cfg.Metrics != nil {
		d.wg.Go(d.metricsLoop)
	}
	return nil
}

func (d *DurableEmitter) backlogLoop() {
	ticker := time.NewTicker(d.cfg.BacklogPollInterval)
	defer ticker.Stop()

	ctx, cancel := d.stopCh.NewCtx()
	defer cancel()
	for {
		select {
		case <-d.stopCh:
			return
		case <-ticker.C:
			d.refreshBacklog(ctx)
		}
	}
}

// refreshBacklog starts a new generation from the store's estimate; on error the
// current snapshot is kept.
func (d *DurableEmitter) refreshBacklog(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	n, err := d.backlogEstimator.EstimateBacklog(ctx)
	if err != nil {
		d.eng.Warnw("DurableEmitter: backlog estimate failed; keeping last estimate", "estimate", d.estimatedBacklog(), "error", err)
		return
	}
	// CAS so that overlapping refreshes cannot discard a generation that writers
	// have already recorded into.
	for {
		old := d.backlogSnap.Load()
		if d.backlogSnap.CompareAndSwap(old, &backlogSnapshot{rows: n, cur: new(backlogGen), prev: old.cur}) {
			return
		}
	}
}

// estimateBacklog derives the backlog from the last poll and this process's own
// writes, erring towards overcounting:
//   - inserts count from admission (inflight) and, until removed, for the current
//     and previous generation, which covers the store estimate lagging recent
//     commits by up to one poll interval;
//   - removals of other rows are subtracted only if they started after the poll,
//     since earlier ones may already be reflected in it.
//
// Load order matters. inflight comes before the snapshot because settleBacklog
// adds to the current generation before decrementing inflight. Removal counters
// come before added because a row is always added before it is removed.
func (d *DurableEmitter) estimateBacklog(inflight int64) int64 {
	snap := d.backlogSnap.Load()
	removed := snap.cur.removed.Load() + snap.cur.gone.Load() + snap.prev.gone.Load()
	return snap.rows + snap.prev.added.Load() + snap.cur.added.Load() - removed + inflight
}

func (d *DurableEmitter) estimatedBacklog() int64 {
	return d.estimateBacklog(d.backlogInflight.Load())
}

// backlogged reports whether the estimated backlog is at or above MaxQueueDepth.
func (d *DurableEmitter) backlogged() bool {
	return d.backlogEstimator != nil && d.estimatedBacklog() >= d.cfg.MaxQueueDepth
}

// reserveBacklog admits one insert, counting it before it runs so concurrent
// emits cannot all pass the same estimate. On false the insert must be
// rejected; on true, settleBacklog must follow.
func (d *DurableEmitter) reserveBacklog() bool {
	if d.backlogEstimator == nil {
		return true
	}
	if d.estimateBacklog(d.backlogInflight.Add(1)) > d.cfg.MaxQueueDepth {
		d.backlogInflight.Add(-1)
		return false
	}
	return true
}

// settleBacklog resolves a reservation. reachedStore is whether the insert was
// issued to the store, in which case the row may exist even if it failed. It
// returns the generation the row was counted in, which its delete must report.
func (d *DurableEmitter) settleBacklog(reachedStore bool) *backlogGen {
	if d.backlogEstimator == nil {
		return nil
	}
	var gen *backlogGen
	if reachedStore {
		gen = d.backlogSnap.Load().cur
		gen.added.Add(1)
	}
	d.backlogInflight.Add(-1)
	return gen
}

// removalGen returns the generation a delete or purge starting now is charged
// to, or nil when back-pressure is disabled.
func (d *DurableEmitter) removalGen() *backlogGen {
	if d.backlogEstimator == nil {
		return nil
	}
	return d.backlogSnap.Load().cur
}

// recordRemovals accounts for a delete or purge that removed n rows. started is
// removalGen() from before it ran; gens[i] is the generation the i-th targeted
// row was counted in, or nil. No gens means all n rows are other rows.
//
// A delete may remove fewer rows than targeted without saying which, so each
// group is credited only the removals it must have had. A row is therefore never
// subtracted twice, e.g. when retransmit and the original delivery both delete it.
func (d *DurableEmitter) recordRemovals(started *backlogGen, gens []*backlogGen, n int64) {
	if started == nil || n <= 0 {
		return
	}
	snap := d.backlogSnap.Load()
	var inCur, inPrev int64
	for _, g := range gens {
		switch g {
		case snap.cur:
			inCur++
		case snap.prev:
			inPrev++
		}
	}
	// Rows counted in an older generation are assumed reflected in the store
	// estimate, so they are removed like other rows.
	targeted := max(int64(len(gens)), n)
	atLeast := func(group int64) int64 { return max(0, n-(targeted-group)) }
	snap.cur.gone.Add(atLeast(inCur))
	snap.prev.gone.Add(atLeast(inPrev))
	started.removed.Add(atLeast(targeted - inCur - inPrev))
}

// recordDeleteFailure starts (or extends) the retransmit pause.
func (d *DurableEmitter) recordDeleteFailure(err error) {
	if err != nil {
		d.deleteFailedAt.Store(time.Now().UnixNano())
	}
}

// EmitAsync runs Emit in a background goroutine and ignores the result, so the
// caller is never blocked on the DB insert. Use it on hot paths where the
// durable emitter's value is persistence for retransmit (not inline delivery)
// and the real-time beholder emit already happened. The passed ctx is detached
// so the emit is not cancelled when the caller's ctx ends.
func (d *DurableEmitter) EmitAsync(ctx context.Context, body []byte, attrKVs ...any) {
	emitCtx := context.WithoutCancel(ctx)
	go func() {
		_ = d.Emit(emitCtx, body, attrKVs...)
	}()
}

// Emit persists the event then hands it to the BatchEmitter for async delivery.
// Returns nil once the insert is accepted (or the coalesced insert path
// completes successfully). Returns an error when the service is not in the
// Started state (e.g. before Start or after Close).
func (d *DurableEmitter) Emit(ctx context.Context, body []byte, attrKVs ...any) error {
	return d.eng.IfStarted(func() (err error) {
		ctx, span := d.tracer.Start(ctx, spanEmit)
		defer func() {
			if err != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, err.Error())
			}
			span.End()
		}()
		tEmitTotal := time.Now()
		defer func() {
			if d.metrics != nil {
				d.metrics.emitTotalDuration.Record(ctx, time.Since(tEmitTotal).Seconds(), d.metrics.with())
			}
		}()
		emitFail := func() {
			if d.metrics != nil {
				d.metrics.emitFail.Add(ctx, 1, d.metrics.with())
			}
		}
		sourceDomain, entityType, err := beholder.ExtractSourceAndType(attrKVs...)
		if err != nil {
			emitFail()
			return err
		}

		span.SetAttributes(
			attribute.String("source_domain", sourceDomain),
			attribute.String("entity_type", entityType),
		)

		attrs := parseAttrs(attrKVs...)
		ensureIdempotencyKey(attrs, sourceDomain, entityType, body)

		event, err := chipingress.NewEvent(sourceDomain, entityType, body, attrs)
		if err != nil {
			emitFail()
			return err
		}

		event.SetExtension("emitter", "DurableEmitter")

		eventPb, err := chipingress.EventToProto(event)
		if err != nil {
			emitFail()
			return fmt.Errorf("failed to convert event to proto: %w", err)
		}

		payload, err := proto.Marshal(eventPb)
		if err != nil {
			emitFail()
			return fmt.Errorf("failed to marshal event proto: %w", err)
		}

		maxEventBytes := d.cfg.MaxEventBytes
		if maxEventBytes <= 0 {
			maxEventBytes = DefaultMaxEventBytes
		}
		if len(payload) > maxEventBytes {
			emitFail()
			return fmt.Errorf("%w: %d bytes, max %d", ErrEventTooLarge, len(payload), maxEventBytes)
		}

		if !d.reserveBacklog() {
			emitFail()
			if d.metrics != nil {
				d.metrics.backpressureReject.Add(ctx, 1, d.metrics.with())
			}
			return ErrBacklogged
		}
		reachedStore, settled := false, false
		defer func() {
			if !settled {
				d.settleBacklog(reachedStore)
			}
		}()

		var id int64
		var insElapsed time.Duration

		if d.insertCh != nil {
			// Write coalescing: send payload to the batch insert loop and block
			// until the multi-row INSERT completes.
			req := &insertRequest{
				payload: payload,
				result:  make(chan insertResult, 1),
			}
			var res insertResult
			var cerr error
			func() {
				d.insertInFlight.Add(1)
				defer d.insertInFlight.Add(-1)
				if d.insertShutdown.Load() {
					cerr = errors.New("durable emitter closed")
					return
				}
				tIns := time.Now()
				select {
				case d.insertCh <- req:
					reachedStore = true
				case <-ctx.Done():
					cerr = ctx.Err()
					return
				}
				res = <-req.result
				insElapsed = time.Since(tIns)
			}()
			if cerr != nil {
				if errors.Is(cerr, context.Canceled) || errors.Is(cerr, context.DeadlineExceeded) {
					emitFail()
				}
				return cerr
			}
			if h := d.cfg.Hooks; h != nil && h.OnEmitInsert != nil {
				h.OnEmitInsert(insElapsed, res.err)
			}
			if d.metrics != nil {
				d.metrics.recordEmitDuration(ctx, insElapsed, res.err)
				if res.err != nil {
					d.metrics.emitFail.Add(ctx, 1, d.metrics.with())
				} else {
					d.metrics.emitSuccess.Add(ctx, 1, d.metrics.with())
				}
			}
			if res.err != nil {
				return fmt.Errorf("failed to persist event: %w", res.err)
			}
			id = res.id
		} else {
			tIns := time.Now()
			reachedStore = true
			id, err = d.store.Insert(ctx, payload)
			insElapsed = time.Since(tIns)
			if h := d.cfg.Hooks; h != nil && h.OnEmitInsert != nil {
				h.OnEmitInsert(insElapsed, err)
			}
			if d.metrics != nil {
				d.metrics.recordEmitDuration(ctx, insElapsed, err)
				if err != nil {
					d.metrics.emitFail.Add(ctx, 1, d.metrics.with())
				} else {
					d.metrics.emitSuccess.Add(ctx, 1, d.metrics.with())
				}
			}
			if err != nil {
				return fmt.Errorf("failed to persist event: %w", err)
			}
		}

		// Settled before delivery can delete the row.
		gen := d.settleBacklog(true)
		settled = true

		// Hand off to the batch emitter. The callback fires once the batch
		// containing this event is sent (success or failure).
		t0Publish := time.Now()
		if qErr := d.batchEmitter.QueueMessage(eventPb, d.deliveryCallback(id, gen, eventPb, t0Publish, publishPhaseBatch, span.SpanContext())); qErr != nil {
			d.eng.Warnw("DurableEmitter: batch emitter buffer full, relying on retransmit", "id", id)
			if d.metrics != nil {
				d.metrics.batchEnqueueBufferFull.Add(ctx, 1,
					d.metrics.with(attribute.String("phase", publishPhaseBatch.String())))
			}
		}
		return nil
	})
}

// deliveryCallback returns the function passed to BatchEmitter.QueueMessage.
// On success, it deletes the delivered event. On failure, it leaves the event
// in the DB for the retransmit loop. gen is the backlog generation the event's
// insert was counted in, nil for retransmits.
func (d *DurableEmitter) deliveryCallback(id int64, gen *backlogGen, eventPb *chipingress.CloudEventPb, t0Publish time.Time, phase publishPhase, origin trace.SpanContext) func(error) {
	return func(sendErr error) {
		publishElapsed := time.Since(t0Publish)

		// Delivery runs on the batcher goroutine, so it does not inherit the
		// emit/retransmit ctx. The origin is its remote parent so sampling follows
		// the originating span, and it is also linked for correlation.
		_, span := d.tracer.Start(trace.ContextWithRemoteSpanContext(context.Background(), origin), spanDeliver,
			trace.WithLinks(trace.Link{SpanContext: origin}),
			trace.WithAttributes(attribute.String("phase", phase.String())))
		defer span.End()
		if sendErr != nil {
			span.RecordError(sendErr)
			span.SetStatus(codes.Error, sendErr.Error())
		}

		if h := d.cfg.Hooks; h != nil && h.OnBatchPublish != nil {
			h.OnBatchPublish(publishElapsed, 1, sendErr)
		}

		cbCtx, cbCancel := d.stopCh.NewCtx()
		defer cbCancel()

		if d.metrics != nil {
			d.metrics.recordPublish(cbCtx, publishElapsed, phase, sendErr)
			d.metrics.recordPublishBatchEvent(cbCtx, phase, sendErr)
		}

		if sendErr != nil {
			d.eng.Warnw("DurableEmitter: failed to deliver event. Relying on retransmit.", "eventID", eventPb.Id, "err", sendErr)
			return
		}

		// When delete coalescing is enabled the id is handed to the batch-delete
		// workers (one DELETE for many ids); otherwise delete it inline.
		if d.enqueueDelete(pendingDelete{id: id, gen: gen}) {
			return
		}

		// Not derived from stopCh: stop closes it before the batch emitter's final
		// flush, which would cancel the delete for every event acked during shutdown.
		delCtx, delCancel := d.deleteContext()
		defer delCancel()
		started := d.removalGen()
		tDelete := time.Now()
		deleted, deleteErr := d.store.BatchDelete(delCtx, []int64{id})
		deleteElapsed := time.Since(tDelete)

		if h := d.cfg.Hooks; h != nil && h.OnBatchDelete != nil {
			h.OnBatchDelete(deleteElapsed, int(deleted))
		}
		d.recordDeleteFailure(deleteErr)
		d.recordRemovals(started, []*backlogGen{gen}, deleted)
		if deleteErr != nil {
			d.eng.Errorw("failed to delete event from persistence", "id", id, "error", deleteErr)
			return
		}
		if d.metrics != nil {
			d.metrics.deliverComplete.Add(delCtx, deleted, d.metrics.with())
		}
	}
}

// deleteContext bounds an inline delivery delete by PublishTimeout.
func (d *DurableEmitter) deleteContext() (context.Context, context.CancelFunc) {
	if d.cfg.PublishTimeout > 0 {
		return context.WithTimeout(context.Background(), d.cfg.PublishTimeout)
	}
	return context.WithCancel(context.Background())
}

// stop signals background loops to stop and waits for them to finish, then
// stops the batch emitter (which flushes any queued events and waits for all
// in-flight callbacks). It is invoked by the services.Engine when the embedded
// Service is closed.
func (d *DurableEmitter) stop() error {
	if d.insertCh != nil {
		d.insertShutdown.Store(true)
		for d.insertInFlight.Load() > 0 {
			time.Sleep(time.Millisecond)
		}
		close(d.insertCh)
	}
	close(d.stopCh)
	d.wg.Wait()
	// Stop the batch emitter: flushes remaining queued events, waits for all
	// in-flight PublishBatch RPCs, and waits for all delivery callbacks.
	d.batchEmitter.Stop()
	// Delivery callbacks are deleteCh's only producers. Most have finished once
	// batchEmitter.Stop returns, but it can return at its shutdown timeout with some
	// still running; closing under deleteMu waits for in-progress sends (the workers
	// keep draining) and turns any later send into a no-op.
	if d.deleteCh != nil {
		d.deleteMu.Lock()
		d.deleteClosed = true
		close(d.deleteCh)
		d.deleteMu.Unlock()
		d.deleteWg.Wait()
	}
	return nil
}

// insertBatchLoop collects insertRequest items from insertCh and flushes them
// as multi-row INSERTs via BatchInserter.InsertBatch.
func (d *DurableEmitter) insertBatchLoop() {
	batchSize := d.cfg.InsertBatchSize
	linger := d.cfg.InsertBatchFlushInterval
	if linger <= 0 {
		linger = 100 * time.Millisecond
	}
	batch := make([]*insertRequest, 0, batchSize)

	for {
		batch = batch[:0]

		req, ok := <-d.insertCh
		if !ok {
			return
		}
		batch = append(batch, req)

		timer := time.NewTimer(linger)
	collecting:
		for len(batch) < batchSize {
			select {
			case req, ok := <-d.insertCh:
				if !ok {
					timer.Stop()
					break collecting
				}
				batch = append(batch, req)
			case <-timer.C:
				break collecting
			}
		}
		timer.Stop()

		payloads := make([][]byte, len(batch))
		for i, r := range batch {
			payloads[i] = r.payload
		}
		ctx, cancel := context.WithTimeout(context.Background(), d.cfg.PublishTimeout)
		ids, batchErr := d.batchInserter.InsertBatch(ctx, payloads)
		d.metrics.recordInsertBatchSize(ctx, len(payloads), batchErr)
		cancel()
		for i, r := range batch {
			if batchErr != nil {
				r.result <- insertResult{err: batchErr}
			} else {
				r.result <- insertResult{id: ids[i]}
			}
		}
	}
}

// enqueueDelete hands a delivered event id to the delete coalescer. It returns
// false when coalescing is disabled so the caller can delete inline.
// Send is a blocking hand-off; back-pressure here slows the delivery callback
// rather than dropping a delete. After shutdown it skips the delete: the event
// stays persisted and is retransmitted on the next start (at-least-once).
func (d *DurableEmitter) enqueueDelete(del pendingDelete) bool {
	if d.deleteCh == nil {
		return false
	}
	d.deleteMu.RLock()
	defer d.deleteMu.RUnlock()
	if d.deleteClosed {
		d.eng.Debugw("DurableEmitter: delivery confirmed after shutdown; event left for retransmit", "id", del.id)
		return true
	}
	d.deleteCh <- del
	return true
}

// deleteBatchLoop collects delivered event ids from deleteCh and flushes them as
// batched BatchDelete DELETEs, collapsing many single-row DELETEs into one and
// decoupling the delete from the delivery-callback path. On channel close it
// flushes any partially-collected batch before returning.
func (d *DurableEmitter) deleteBatchLoop() {
	batchSize := d.cfg.DeleteBatchSize
	linger := d.cfg.DeleteBatchFlushInterval
	if linger <= 0 {
		linger = 100 * time.Millisecond
	}
	batch := make([]pendingDelete, 0, batchSize)

	for {
		batch = batch[:0]

		del, ok := <-d.deleteCh
		if !ok {
			return
		}
		batch = append(batch, del)

		timer := time.NewTimer(linger)
	collecting:
		for len(batch) < batchSize {
			select {
			case del, ok := <-d.deleteCh:
				if !ok {
					timer.Stop()
					d.flushDeletes(batch)
					return
				}
				batch = append(batch, del)
			case <-timer.C:
				break collecting
			}
		}
		timer.Stop()
		d.flushDeletes(batch)
	}
}

func (d *DurableEmitter) flushDeletes(batch []pendingDelete) {
	if len(batch) == 0 {
		return
	}
	ids := make([]int64, len(batch))
	gens := make([]*backlogGen, len(batch))
	for i, del := range batch {
		ids[i], gens[i] = del.id, del.gen
	}
	ctx, cancel := context.WithTimeout(context.Background(), d.cfg.PublishTimeout)
	defer cancel()

	started := d.removalGen()
	tDelete := time.Now()
	deleted, err := d.store.BatchDelete(ctx, ids)
	deleteElapsed := time.Since(tDelete)

	if h := d.cfg.Hooks; h != nil && h.OnBatchDelete != nil {
		h.OnBatchDelete(deleteElapsed, int(deleted))
	}
	d.recordDeleteFailure(err)
	d.recordRemovals(started, gens, deleted)
	if err != nil {
		d.eng.Errorw("failed to batch delete delivered events", "count", len(ids), "error", err)
		return
	}
	if d.metrics != nil {
		d.metrics.deliverComplete.Add(ctx, deleted, d.metrics.with())
	}
}

func (d *DurableEmitter) retransmitLoop() {
	ticker := time.NewTicker(d.cfg.RetransmitInterval)
	defer ticker.Stop()

	for {
		select {
		case <-d.stopCh:
			return
		case <-ticker.C:
			d.retransmitPending()
		}
	}
}

func (d *DurableEmitter) retransmitPending() {
	if failedAt := d.deleteFailedAt.Load(); failedAt != 0 {
		if since := time.Since(time.Unix(0, failedAt)); since < d.cfg.DeleteFailureRetransmitBackoff {
			d.eng.Debugw("DurableEmitter: retransmit paused while delivery deletes fail", "last_delete_failure_ago", since.String())
			return
		}
	}

	ctx, cancel := d.stopCh.NewCtx()
	defer cancel()

	cutoff := time.Now().Add(-d.cfg.RetransmitAfter)
	pending, err := d.store.ListPending(ctx, cutoff, d.retransmitCursorTs, d.retransmitCursorID, d.cfg.RetransmitBatchSize)
	if err != nil {
		d.eng.Errorw("failed to list pending events", "error", err)
		_, span := d.tracer.Start(ctx, spanRetransmitTick)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.End()
		return
	}

	// Advance the paging cursor. A full page means there may be more rows ahead,
	// so continue after the last one next tick; a short page means we reached the
	// end of the currently-eligible set, so wrap back to the oldest. This lets the
	// loop page through (and past) poison rows instead of re-listing the same head
	// every tick — a poison row is revisited only once per full sweep.
	if len(pending) < d.cfg.RetransmitBatchSize {
		d.retransmitCursorTs = time.Time{}
		d.retransmitCursorID = 0
	} else {
		last := pending[len(pending)-1]
		d.retransmitCursorTs = last.CreatedAt
		d.retransmitCursorID = last.ID
	}

	d.eng.Debugw("DurableEmitter: retransmit pending scan",
		"retransmit_list_batch", len(pending),
		"retransmit_after", d.cfg.RetransmitAfter.String(),
		"list_limit", d.cfg.RetransmitBatchSize,
		"cursor_ts", d.retransmitCursorTs,
		"cursor_id", d.retransmitCursorID,
	)

	if len(pending) == 0 {
		return
	}

	// Idle ticks (nothing pending) are not traced to avoid a constant stream of empty spans.
	ctx, span := d.tracer.Start(ctx, spanRetransmitTick, trace.WithAttributes(attribute.Int("pending", len(pending))))
	defer span.End()
	d.retransmit(ctx, pending)
}

// retransmit re-enqueues pending DB rows through the batch emitter. Each row
// gets its own delivery callback that deletes it on success.
func (d *DurableEmitter) retransmit(ctx context.Context, pending []DurableEvent) {
	var enqueued, skipped int

	for _, pe := range pending {
		select {
		case <-d.stopCh:
			return
		default:
		}

		eventPb := new(chipingress.CloudEventPb)
		if err := proto.Unmarshal(pe.Payload, eventPb); err != nil {
			d.eng.Errorw("DurableEmitter: failed to unmarshal event for retransmit", "id", pe.ID, "error", err)
			span := trace.SpanFromContext(ctx)
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			continue
		}

		id := pe.ID
		if err := d.batchEmitter.QueueMessage(eventPb, d.deliveryCallback(id, nil, eventPb, time.Now(), publishPhaseRetransmit, trace.SpanContextFromContext(ctx))); err != nil {
			skipped++
			if d.metrics != nil {
				d.metrics.batchEnqueueBufferFull.Add(ctx, 1,
					d.metrics.with(attribute.String("phase", publishPhaseRetransmit.String())))
			}
		} else {
			enqueued++
		}
	}

	d.eng.Infow("DurableEmitter: retransmit queued to batch emitter",
		"enqueued", enqueued,
		"skipped_buffer_full", skipped,
		"total_pending", len(pending),
	)
}

const (
	tracerName         = "github.com/smartcontractkit/chainlink-common/pkg/durableemitter"
	spanEmit           = "durable_emitter.emit"
	spanDeliver        = "durable_emitter.deliver"
	spanRetransmitTick = "durable_emitter.retransmit_tick"
	spanExpiryTick     = "durable_emitter.expiry_tick"
)

const defaultExpiryBatchSize = 5000

// purgeUnknown is the domain/subject recorded for expired events whose payload
// could not be decoded, and for stores that cannot return payloads at all.
const purgeUnknown = "unknown"

// purgeKey attributes a purged event by its CloudEvent source (domain) and
// type (subject). Cardinality is bounded by the emitting node's domains and
// entities (single digits by a few dozen).
type purgeKey struct{ domain, subject string }

// purgeKeyOf decodes a stored payload into its attribution. ok is false when the
// payload is not a decodable CloudEvent or lacks a source or type (proto.Unmarshal
// accepts arbitrary bytes as an empty message), in which case the missing parts
// are reported as unknown rather than as an empty label.
func purgeKeyOf(payload []byte) (purgeKey, bool) {
	ev := new(chipingress.CloudEventPb)
	if err := proto.Unmarshal(payload, ev); err != nil {
		return purgeKey{purgeUnknown, purgeUnknown}, false
	}
	k := purgeKey{domain: ev.GetSource(), subject: ev.GetType()}
	ok := true
	if k.domain == "" {
		k.domain, ok = purgeUnknown, false
	}
	if k.subject == "" {
		k.subject, ok = purgeUnknown, false
	}
	return k, ok
}

func (d *DurableEmitter) expiryLoop() {
	ticker := time.NewTicker(d.cfg.ExpiryInterval)
	defer ticker.Stop()

	ctx, cancel := d.stopCh.NewCtx()
	defer cancel()
	for {
		select {
		case <-d.stopCh:
			return
		case <-ticker.C:
			d.purgeExpired(ctx)
		}
	}
}

// purgeExpired runs one expiry pass. With an ExpiredPurger store it deletes in
// bounded batches and attributes every deleted event by domain/subject; other
// stores get the plain count with unknown attribution.
// expiredPurgerOf reports whether the store can attribute purges. The metrics
// wrapper forwards every optional interface, so it is only a purger when the
// store it wraps is one.
func expiredPurgerOf(s DurableEventStore) (ExpiredPurger, bool) {
	if w, ok := s.(*metricsInstrumentedStore); ok {
		if _, inner := w.inner.(ExpiredPurger); !inner {
			return nil, false
		}
		return w, true
	}
	p, ok := s.(ExpiredPurger)
	return p, ok
}

func (d *DurableEmitter) purgeExpired(ctx context.Context) {
	ctx, span := d.tracer.Start(ctx, spanExpiryTick)
	var purged int64
	var purgeErr error
	defer func() {
		span.SetAttributes(attribute.Int64("purged", purged))
		if purgeErr != nil {
			span.RecordError(purgeErr)
			span.SetStatus(codes.Error, purgeErr.Error())
		}
		span.End()
	}()
	purger, ok := expiredPurgerOf(d.store)
	if !ok {
		started := d.removalGen()
		deleted, err := d.store.DeleteExpired(ctx, d.cfg.EventTTL)
		if err != nil {
			d.eng.Errorw("failed to delete expired events", "error", err)
			purgeErr = err
			return
		}
		purged = deleted
		d.recordRemovals(started, nil, deleted)
		if deleted > 0 {
			d.metrics.recordExpiredPurged(ctx, purgeUnknown, purgeUnknown, deleted)
			d.eng.Infow("purged expired events", "count", deleted)
		}
		return
	}

	batch := d.cfg.ExpiryBatchSize
	if batch <= 0 {
		batch = defaultExpiryBatchSize
	}
	counts := make(map[purgeKey]int64)
	var total, undecodable int64
drain:
	for {
		started := d.removalGen()
		payloads, err := purger.DeleteExpiredBatch(ctx, d.cfg.EventTTL, batch)
		if err != nil {
			d.eng.Errorw("failed to delete expired events", "error", err, "purged_before_error", total)
			purgeErr = err
			break
		}
		d.recordRemovals(started, nil, int64(len(payloads)))
		for _, p := range payloads {
			k, ok := purgeKeyOf(p)
			if !ok {
				undecodable++
			}
			counts[k]++
			total++
		}
		if len(payloads) < batch {
			break
		}
		// Stop draining on shutdown, but fall through to record what this pass
		// already deleted: those rows are gone from the store either way.
		select {
		case <-d.stopCh:
			d.eng.Infow("expiry drain interrupted by shutdown", "purged_so_far", total)
			break drain
		default:
		}
	}
	purged = total
	if total == 0 {
		return
	}
	breakdown := make(map[string]int64, len(counts))
	for k, n := range counts {
		d.metrics.recordExpiredPurged(ctx, k.domain, k.subject, n)
		breakdown[k.domain+"/"+k.subject] = n
	}
	// Struct-keyed maps are not JSON-encodable by the logger; key the breakdown by
	// "domain/subject" so the field serializes.
	d.eng.Infow("purged expired events", "count", total, "undecodable", undecodable, "by_domain_subject", breakdown)
}

// observeQueue records the queue gauges. Only the retransmit-owning process
// scans the shared store; while back-pressure is engaged, depth comes from the
// estimate instead of the scan.
func (d *DurableEmitter) observeQueue(ctx context.Context, mc *DurableEmitterMetricsConfig) {
	if !d.retransmitEnabled || !d.isStoreQueue {
		return
	}
	if d.backlogged() {
		d.metrics.queueDepth.Record(ctx, d.estimatedBacklog(), d.metrics.with())
		return
	}
	obs, ok := d.store.(DurableQueueObserver)
	if !ok {
		return
	}
	st, err := obs.ObserveDurableQueue(ctx, d.cfg.EventTTL)
	if err != nil {
		d.eng.Debugw("DurableEmitter: queue observe failed; keeping last depth", "error", err)
		return
	}
	d.metrics.queueDepth.Record(ctx, st.TotalRows, d.metrics.with())
	d.metrics.recordQueueStats(ctx, st, mc.MaxQueuePayloadBytes)
}

func (d *DurableEmitter) metricsLoop() {
	mc := d.cfg.Metrics
	poll := mc.PollInterval
	if poll <= 0 {
		poll = 10 * time.Second
	}

	ctx, cancel := d.stopCh.NewCtx()
	defer cancel()

	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		select {
		case <-d.stopCh:
			return
		case <-ticker.C:
			d.observeQueue(ctx, mc)
			if d.insertCh != nil {
				if c := cap(d.insertCh); c > 0 {
					d.metrics.insertCoalescerFill.Record(ctx, float64(len(d.insertCh))/float64(c), d.metrics.with())
				}
			} else {
				d.metrics.insertCoalescerFill.Record(ctx, 0, d.metrics.with())
			}
			if d.deleteCh != nil {
				if c := cap(d.deleteCh); c > 0 {
					d.metrics.deleteCoalescerFill.Record(ctx, float64(len(d.deleteCh))/float64(c), d.metrics.with())
				}
			} else {
				d.metrics.deleteCoalescerFill.Record(ctx, 0, d.metrics.with())
			}
			d.metrics.pollProcessGauges(ctx)
		}
	}
}

// ensureIdempotencyKey sets attrs[IdempotencyKeyAttr] to a deterministic hash
// of source, type, and body when the caller did not supply a non-empty key.
func ensureIdempotencyKey(attrs map[string]any, sourceDomain, entityType string, body []byte) {
	if val, ok := attrs[chipingress.IdempotencyKeyAttr].(string); ok && val != "" {
		return
	}
	attrs[chipingress.IdempotencyKeyAttr] = defaultIdempotencyKey(sourceDomain, entityType, body)
}

func defaultIdempotencyKey(sourceDomain, entityType string, body []byte) string {
	h := sha256.New()
	for _, s := range []string{sourceDomain, entityType} {
		h.Write(binary.BigEndian.AppendUint32(nil, uint32(len(s))))
		h.Write([]byte(s))
	}
	h.Write(binary.BigEndian.AppendUint32(nil, uint32(len(body))))
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

// parseAttrs converts a variadic slice of (key, value) pairs (with optional
// embedded map[string]any) into a flat attributes map.
func parseAttrs(attrKVs ...any) map[string]any {
	a := make(map[string]any, len(attrKVs)/2)
	l := len(attrKVs)
	for i := 0; i < l; {
		switch t := attrKVs[i].(type) {
		case map[string]any:
			maps.Copy(a, t)
			i++
		case string:
			if i+1 >= l {
				break
			}
			a[t] = attrKVs[i+1]
			i += 2
		default:
			return a
		}
	}
	return a
}
