package host

import (
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/bytecodealliance/wasmtime-go/v50"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/smartcontractkit/chainlink-common/pkg/contexts"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"
	"github.com/smartcontractkit/chainlink-common/pkg/settings/cresettings"
	"github.com/smartcontractkit/chainlink-common/pkg/settings/limits"
	sdkpb "github.com/smartcontractkit/chainlink-protos/cre/go/sdk"
)

const watGetSecrets = `
	(module
	  (import "env" "get_secrets" (func $get_secrets (param i32 i32 i32 i32) (result i64)))
	  (memory (export "memory") 1)
	  (func (export "_start"))
	  (func (export "get_secrets") (param i32 i32 i32 i32) (result i64)
	    (call $get_secrets (local.get 0) (local.get 1) (local.get 2) (local.get 3)))
	)`

// TestRegressionGetSecretsRejectsOversizedBatches is a regression test for a node OOM: a guest could
// send a get_secrets batch of millions of empty items, each of which the node expanded into a
// Vault request carrying every encryption key. The batch is now bounded by VaultRequestBatchSizeLimit,
// the limit the Vault DON enforces, before it is decoded.
func TestRegressionGetSecretsRejectsOversizedBatches(t *testing.T) {
	t.Parallel()

	require.Equal(t, 10, cresettings.Default.VaultRequestBatchSizeLimit.DefaultValue)
	limit := cresettings.Default.VaultRequestBatchSizeLimit.DefaultValue

	ctx := contexts.WithCRE(t.Context(), contexts.CRE{Workflow: "workflow-id"})
	newCall := func(t *testing.T, l limits.BoundLimiter[int]) func(req []byte, reqLen int32) string {
		exec := newTestExec(10, &slowCapStub{})
		exec.ctx = ctx
		exec.module = &module{
			cfg: &ModuleConfig{MaxSecretsBatchLimiter: l},
			defaultLimiters: moduleLimiters{
				maxSecretsBatch:        limits.NewUpperBoundLimiter(limit),
				maxSecretKeySize:       limits.NewUpperBoundLimiter(cresettings.Default.VaultIdentifierKeySizeLimit.DefaultValue),
				maxSecretNamespaceSize: limits.NewUpperBoundLimiter(cresettings.Default.VaultIdentifierNamespaceSizeLimit.DefaultValue),
				maxSecretOwnerSize:     limits.NewUpperBoundLimiter(cresettings.Default.VaultIdentifierOwnerSizeLimit.DefaultValue),
			},
			metrics: &fakeModuleMetrics{},
		}
		engine := wasmtime.NewEngine()
		wasmBytes, err := wasmtime.Wat2Wasm(watGetSecrets)
		require.NoError(t, err)
		mod, err := wasmtime.NewModule(engine, wasmBytes)
		require.NoError(t, err)
		store := wasmtime.NewStore(engine)
		linker := wasmtime.NewLinker(engine)
		require.NoError(t, linker.FuncWrap("env", "get_secrets", createGetSecretsFn(logger.Test(t), exec)))
		inst, err := linker.Instantiate(store, mod)
		require.NoError(t, err)
		mem := inst.GetExport(store, "memory").Memory()

		const respOffset, respSize = int32(32768), int32(256)
		return func(req []byte, reqLen int32) string {
			memWrite(t, mem, store, 0, req)
			result, err := inst.GetExport(store, "get_secrets").Func().Call(store, int32(0), reqLen, respOffset, respSize)
			require.NoError(t, err)
			n := result.(int64)
			if n >= 0 {
				return ""
			}
			return string(memRead(t, mem, store, respOffset, int32(-n)))
		}
	}

	callBatch := func(call func([]byte, int32) string, b []byte) string { return call(b, int32(len(b))) }
	batch := func(t *testing.T, n int) []byte {
		reqs := make([]*sdkpb.SecretRequest, n)
		for i := range reqs {
			reqs[i] = &sdkpb.SecretRequest{}
		}
		b, err := proto.Marshal(&sdkpb.GetSecretsRequest{Requests: reqs, CallbackId: 1})
		require.NoError(t, err)
		return b
	}

	t.Run("default limiter", func(t *testing.T) {
		call := newCall(t, nil)

		t.Run("empty items above the limit are rejected", func(t *testing.T) {
			assert.Contains(t, callBatch(call, batch(t, limit+1)), "secrets batch of 11 requests exceeds the limit of 10")
		})

		t.Run("a batch of exactly the limit passes the check", func(t *testing.T) {
			assert.Empty(t, callBatch(call, batch(t, limit)))
		})
	})

	t.Run("injected limiter is honoured", func(t *testing.T) {
		call := newCall(t, limits.NewUpperBoundLimiter(2))
		assert.Contains(t, callBatch(call, batch(t, 3)), "exceeds the limit of 2")
		assert.Empty(t, callBatch(call, batch(t, 2)))
	})

	t.Run("recoverable settings error falls back to the limiter's value", func(t *testing.T) {
		call := newCall(t, &erroringBoundLimiter{limit: 10, err: errors.New("settings unavailable")})
		assert.Contains(t, callBatch(call, batch(t, 11)), "exceeds the limit of 10")
		assert.Empty(t, callBatch(call, batch(t, 10)))
	})

	t.Run("requests above the byte bound are rejected before reading guest memory", func(t *testing.T) {
		call := newCall(t, nil)
		// Larger than the guest's single page, so this would fail as out of bounds if read.
		errStr := call(nil, 20_000_002)
		assert.Contains(t, errStr, "exceeds the maximum of 2026 bytes")
	})

	t.Run("missing tenant is rejected", func(t *testing.T) {
		call := newCall(t, &erroringBoundLimiter{err: limits.ErrMissingTenant{}})
		assert.Contains(t, callBatch(call, batch(t, 1)), "failed to get secrets batch limit")
	})
}

// TestMaxSecretRequestEncodedLen pins the size estimate to the real encoding of a maximal entry,
// and checks a worst-case batch fits the byte bound.
func TestMaxSecretRequestEncodedLen(t *testing.T) {
	t.Parallel()

	key := cresettings.Default.VaultIdentifierKeySizeLimit.DefaultValue
	ns := cresettings.Default.VaultIdentifierNamespaceSizeLimit.DefaultValue
	owner := cresettings.Default.VaultIdentifierOwnerSizeLimit.DefaultValue
	item := &sdkpb.SecretRequest{Id: strings.Repeat("k", int(key)), Namespace: strings.Repeat("n", int(ns))}
	entry, err := proto.Marshal(&sdkpb.GetSecretsRequest{Requests: []*sdkpb.SecretRequest{item}})
	require.NoError(t, err)

	// The guest's SecretRequest has no owner, so the estimate adds an owner field (tag, length, value)
	// on top of the real encoding. An empty owner still costs its tag and length.
	assert.Equal(t, len(entry)+2, maxSecretRequestEncodedLen(key, ns, 0))
	assert.Equal(t, len(entry)+2+int(owner), maxSecretRequestEncodedLen(key, ns, owner))

	limit := cresettings.Default.VaultRequestBatchSizeLimit.DefaultValue
	reqs := slices.Repeat([]*sdkpb.SecretRequest{item}, limit)
	b, err := proto.Marshal(&sdkpb.GetSecretsRequest{Requests: reqs, CallbackId: math.MinInt32})
	require.NoError(t, err)
	assert.LessOrEqual(t, len(b), limit*maxSecretRequestEncodedLen(key, ns, owner)+secretsRequestEncodedOverhead)
}
