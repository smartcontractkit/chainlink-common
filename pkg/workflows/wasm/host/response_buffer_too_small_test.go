package host

import (
	"testing"

	"github.com/bytecodealliance/wasmtime-go/v50"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"

	"github.com/smartcontractkit/chainlink-common/pkg/logger"
	"github.com/smartcontractkit/chainlink-common/pkg/settings/limits"
	sdkpb "github.com/smartcontractkit/chainlink-protos/cre/go/sdk"
)

func TestAwaitCapabilities_ResponseBufferTooSmall(t *testing.T) {
	t.Parallel()

	metrics := &fakeModuleMetrics{}
	ch := make(chan *sdkpb.CapabilityResponse, 1)
	ch <- &sdkpb.CapabilityResponse{Response: &sdkpb.CapabilityResponse_Payload{
		Payload: &anypb.Any{TypeUrl: "fake", Value: make([]byte, 1000)},
	}}
	exec := &execution[*sdkpb.ExecutionResult]{
		ctx: t.Context(),
		module: &module{
			cfg:     &ModuleConfig{MaxAwaitCapabilitiesBatchLimiter: limits.NewUpperBoundLimiter(10)},
			metrics: metrics,
		},
		capabilityResponses: map[int32]<-chan *sdkpb.CapabilityResponse{1: ch},
	}

	engine := wasmtime.NewEngine()
	wasmBytes, err := wasmtime.Wat2Wasm(watAwait)
	require.NoError(t, err)
	mod, err := wasmtime.NewModule(engine, wasmBytes)
	require.NoError(t, err)
	store := wasmtime.NewStore(engine)
	linker := wasmtime.NewLinker(engine)
	lggr := logger.Test(t)
	require.NoError(t, linker.FuncWrap("env", "await_capabilities", createAwaitCapsFn(lggr, exec)))
	require.NoError(t, linker.FuncWrap("env", "await_secrets", createAwaitSecretsFn(lggr, exec)))
	inst, err := linker.Instantiate(store, mod)
	require.NoError(t, err)
	mem := inst.GetExport(store, "memory").Memory()

	req, err := proto.Marshal(&sdkpb.AwaitCapabilitiesRequest{Ids: []int32{1}})
	require.NoError(t, err)
	memWrite(t, mem, store, 0, req)

	const respOffset, respSize = int32(4096), int32(256)
	result, err := inst.GetExport(store, "await_capabilities").Func().Call(store, int32(0), int32(len(req)), respOffset, respSize)
	require.NoError(t, err)
	n := result.(int64)
	require.Negative(t, n)

	errStr := string(memRead(t, mem, store, respOffset, int32(-n)))
	assert.Contains(t, errStr, ResponseBufferTooSmall)
	assert.Regexp(t, `response is \d+ bytes, buffer is 256 bytes`, errStr)
	assert.Equal(t, map[string]int{"await_capabilities": 1}, metrics.responseBufferTooSmall)
}
