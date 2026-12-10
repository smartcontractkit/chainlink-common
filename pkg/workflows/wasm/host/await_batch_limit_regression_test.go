package host

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"

	"github.com/bytecodealliance/wasmtime-go/v50"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/smartcontractkit/chainlink-common/pkg/contexts"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"
	"github.com/smartcontractkit/chainlink-common/pkg/settings/cresettings"
	"github.com/smartcontractkit/chainlink-common/pkg/settings/limits"
	sdkpb "github.com/smartcontractkit/chainlink-protos/cre/go/sdk"
)

const watAwait = `
	(module
	  (import "env" "await_capabilities" (func $await_capabilities (param i32 i32 i32 i32) (result i64)))
	  (import "env" "await_secrets" (func $await_secrets (param i32 i32 i32 i32) (result i64)))
	  (memory (export "memory") 1)
	  (func (export "_start"))
	  (func (export "await_capabilities") (param i32 i32 i32 i32) (result i64)
	    (call $await_capabilities (local.get 0) (local.get 1) (local.get 2) (local.get 3)))
	  (func (export "await_secrets") (param i32 i32 i32 i32) (result i64)
	    (call $await_secrets (local.get 0) (local.get 1) (local.get 2) (local.get 3)))
	)`

// TestRegressionAwaitRejectsOversizedBatches is a regression test for a host-memory amplification
// finding in await_capabilities / await_secrets. The host copied and decoded the guest's request and
// then sized a map from the decoded ID count before validating any ID, so a ~59MB packed request of
// zero IDs made the host allocate GBs of memory. Requests are now bounded both in bytes, before
// they are read, and in decoded IDs.
func TestRegressionAwaitRejectsOversizedBatches(t *testing.T) {
	t.Parallel()

	lf := limits.Factory{Logger: logger.Test(t)}
	capsLimiter, err := limits.MakeUpperBoundLimiter(lf, cresettings.Default.PerWorkflow.CapabilityAwaitBatchLimit)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, capsLimiter.Close()) })
	secretsLimiter, err := limits.MakeUpperBoundLimiter(lf, cresettings.Default.PerWorkflow.SecretsAwaitBatchLimit)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, secretsLimiter.Close()) })
	require.Equal(t, 100, cresettings.Default.PerWorkflow.CapabilityAwaitBatchLimit.DefaultValue)
	require.Equal(t, 10, cresettings.Default.PerWorkflow.SecretsAwaitBatchLimit.DefaultValue)

	call := newAwaitHarness(t, contexts.WithCRE(t.Context(), contexts.CRE{Workflow: "workflow-id"}), capsLimiter, secretsLimiter)

	marshaledMinIDs := func(t *testing.T, n int) []byte {
		b, err := proto.Marshal(&sdkpb.AwaitCapabilitiesRequest{Ids: slices.Repeat([]int32{math.MinInt32}, n)})
		require.NoError(t, err)
		return b
	}
	// One packed record per ID, each holding a 10-byte varint, is the largest encoding the
	// decoder accepts without non-minimal varints, so it pins maxAwaitIDEncodedLen.
	worstCaseIDs := func(n int) []byte {
		id := int32(math.MinInt32)
		var b []byte
		for range n {
			b = protowire.AppendTag(b, 1, protowire.BytesType)
			b = protowire.AppendBytes(b, protowire.AppendVarint(nil, uint64(id)))
		}
		return b
	}

	for _, tc := range []struct {
		fn    string
		limit int
	}{
		{"await_capabilities", 100},
		{"await_secrets", 10},
	} {
		fn, limit := tc.fn, tc.limit
		maxBytes := fmt.Sprintf("exceeds the maximum of %d bytes", limit*12)
		t.Run(fn, func(t *testing.T) {
			t.Run("finding's exploit size is rejected before reading guest memory", func(t *testing.T) {
				// Far larger than the guest's single page, so this would fail as out of bounds if read.
				errStr := call(t, fn, nil, 58_834_949)
				assert.Contains(t, errStr, maxBytes)
			})

			t.Run("more ids than the batch limit are rejected", func(t *testing.T) {
				req := packedZeroIDs(limit + 1)
				errStr := call(t, fn, req, int32(len(req)))
				assert.Contains(t, errStr, fmt.Sprintf("exceeds the batch limit of %d", limit))
			})

			t.Run("ids up to the batch limit are accepted", func(t *testing.T) {
				req := packedZeroIDs(limit)
				errStr := call(t, fn, req, int32(len(req)))
				assert.Contains(t, errStr, "failed to get call from store : 0")
			})

			t.Run("marshaled ids with maximal varints up to the batch limit are accepted", func(t *testing.T) {
				req := marshaledMinIDs(t, limit)
				errStr := call(t, fn, req, int32(len(req)))
				assert.Contains(t, errStr, "failed to get call from store")
			})

			t.Run("worst-case id encoding up to the batch limit is accepted", func(t *testing.T) {
				req := worstCaseIDs(limit)
				require.Len(t, req, limit*12)
				errStr := call(t, fn, req, int32(len(req)))
				assert.Contains(t, errStr, "failed to get call from store : -2147483648")
			})

			t.Run("one byte over the worst-case encoding is rejected", func(t *testing.T) {
				req := append(worstCaseIDs(limit), 0)
				errStr := call(t, fn, req, int32(len(req)))
				assert.Contains(t, errStr, maxBytes)
			})
		})
	}
}

// TestAwaitBatchLimitSettingsErrors checks that a degraded settings service doesn't fail every await
// call: recoverable errors fall back to the limiter's value, while a missing tenant still rejects.
func TestAwaitBatchLimitSettingsErrors(t *testing.T) {
	t.Parallel()

	ctx := contexts.WithCRE(t.Context(), contexts.CRE{Workflow: "workflow-id"})
	for _, fn := range []string{"await_capabilities", "await_secrets"} {
		t.Run(fn, func(t *testing.T) {
			t.Run("recoverable error uses the fallback limit", func(t *testing.T) {
				l := &erroringBoundLimiter{limit: 100, err: errors.New("settings unavailable")}
				call := newAwaitHarness(t, ctx, l, l)

				req := packedZeroIDs(100)
				assert.Contains(t, call(t, fn, req, int32(len(req))), "failed to get call from store : 0")

				req = packedZeroIDs(101)
				assert.Contains(t, call(t, fn, req, int32(len(req))), "exceeds the batch limit of 100")

				assert.Contains(t, call(t, fn, nil, 58_834_949), "exceeds the maximum of 1200 bytes")
			})

			t.Run("missing tenant is rejected", func(t *testing.T) {
				l := &erroringBoundLimiter{err: limits.ErrMissingTenant{}}
				call := newAwaitHarness(t, ctx, l, l)

				req := packedZeroIDs(1)
				assert.Contains(t, call(t, fn, req, int32(len(req))), "failed to get await batch limit")
			})
		})
	}
}

type erroringBoundLimiter struct {
	limit int
	err   error
}

func (l *erroringBoundLimiter) Limit(context.Context) (int, error) { return l.limit, l.err }
func (l *erroringBoundLimiter) Check(context.Context, int) error   { return l.err }
func (l *erroringBoundLimiter) Close() error                       { return nil }

func packedZeroIDs(n int) []byte {
	b := []byte{0x0a}
	b = protowire.AppendVarint(b, uint64(n))
	return append(b, make([]byte, n)...)
}

// newAwaitHarness links the await host functions into a minimal guest and returns a func that
// writes req into guest memory, calls fn with reqLen, and returns the error written back.
func newAwaitHarness(t *testing.T, ctx context.Context, capsLimiter, secretsLimiter limits.BoundLimiter[int]) func(t *testing.T, fn string, req []byte, reqLen int32) string {
	exec := &execution[*sdkpb.ExecutionResult]{
		ctx: ctx,
		module: &module{
			cfg: &ModuleConfig{
				MaxAwaitCapabilitiesBatchLimiter: capsLimiter,
				MaxAwaitSecretsBatchLimiter:      secretsLimiter,
			},
			metrics: &fakeModuleMetrics{},
		},
		capabilityResponses: map[int32]<-chan *sdkpb.CapabilityResponse{},
		secretsResponses:    map[int32]<-chan *secretsResponse{},
	}

	lggr := logger.Test(t)
	engine := wasmtime.NewEngine()
	wasmBytes, err := wasmtime.Wat2Wasm(watAwait)
	require.NoError(t, err)
	mod, err := wasmtime.NewModule(engine, wasmBytes)
	require.NoError(t, err)
	store := wasmtime.NewStore(engine)
	linker := wasmtime.NewLinker(engine)
	require.NoError(t, linker.FuncWrap("env", "await_capabilities", createAwaitCapsFn(lggr, exec)))
	require.NoError(t, linker.FuncWrap("env", "await_secrets", createAwaitSecretsFn(lggr, exec)))
	inst, err := linker.Instantiate(store, mod)
	require.NoError(t, err)
	mem := inst.GetExport(store, "memory").Memory()

	const respOffset, respSize = int32(4096), int32(256)
	return func(t *testing.T, fn string, req []byte, reqLen int32) string {
		memWrite(t, mem, store, 0, req)
		result, err := inst.GetExport(store, fn).Func().Call(store, int32(0), reqLen, respOffset, respSize)
		require.NoError(t, err)
		n := result.(int64)
		require.Negative(t, n)
		return string(memRead(t, mem, store, respOffset, int32(-n)))
	}
}
