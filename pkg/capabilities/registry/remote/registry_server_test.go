package remote

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	ocrtypes "github.com/smartcontractkit/libocr/offchainreporting2plus/types"

	"github.com/smartcontractkit/chainlink-common/pkg/capabilities"
	"github.com/smartcontractkit/chainlink-common/pkg/capabilities/registry"
	registrypb "github.com/smartcontractkit/chainlink-common/pkg/capabilities/registry/remote/pb"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"
)

type stubCapability struct{ info capabilities.CapabilityInfo }

func (s stubCapability) Info(context.Context) (capabilities.CapabilityInfo, error) {
	return s.info, nil
}

// blockingRegistry pauses Get after the lookup so a Remove can interleave.
type blockingRegistry struct {
	registry.CapabilitiesRegistry
	mu        sync.Mutex
	caps      map[string]capabilities.BaseCapability
	looked    chan struct{}
	resumeGet chan struct{}
}

func (r *blockingRegistry) Get(_ context.Context, id string) (capabilities.BaseCapability, error) {
	r.mu.Lock()
	c := r.caps[id]
	r.mu.Unlock()
	close(r.looked)
	<-r.resumeGet
	return c, nil
}

func (r *blockingRegistry) Remove(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.caps, id)
	return nil
}

func TestServer_RemoveDuringGetDoesNotLeakPublishedCapability(t *testing.T) {
	ctx := t.Context()
	id := "cap@1.0.0"
	impl := &blockingRegistry{
		caps:      map[string]capabilities.BaseCapability{id: stubCapability{capabilities.MustNewCapabilityInfo(id, capabilities.CapabilityTypeAction, "")}},
		looked:    make(chan struct{}),
		resumeGet: make(chan struct{}),
	}
	st := &servingTransport{Transport: newBufnetTransport(t, newBufnet()), serving: map[string]int{}}
	srv := NewCapabilitiesRegistryServer(logger.Test(t), impl, st)

	var getErr error
	getDone := make(chan struct{})
	go func() {
		defer close(getDone)
		_, getErr = srv.Get(ctx, &registrypb.GetRequest{Id: id})
	}()
	<-impl.looked

	_, err := srv.Remove(ctx, &registrypb.RemoveRequest{Id: id})
	require.NoError(t, err)

	close(impl.resumeGet)
	<-getDone

	assert.ErrorIs(t, getErr, errRemovedDuringLookup)

	require.Equal(t, 0, st.servingCount(id), "removed capability is still published")
}

// ocr3ConfigRegistry answers ConfigForCapability with one OCR3 config.
type ocr3ConfigRegistry struct {
	registry.CapabilitiesRegistry
	config ocrtypes.ContractConfig
}

func (r ocr3ConfigRegistry) ConfigForCapability(context.Context, string, uint32) (capabilities.CapabilityConfiguration, error) {
	return capabilities.CapabilityConfiguration{Ocr3Configs: map[string]ocrtypes.ContractConfig{"__default__": r.config}}, nil
}

// TestServer_ConfigForCapabilityTransmitters checks transmitters are served whether or not they are 0x-prefixed, as
// the node's own OCR3 configs are.
func TestServer_ConfigForCapabilityTransmitters(t *testing.T) {
	config := ocrtypes.ContractConfig{Transmitters: []ocrtypes.Account{"0xAbCd", "abcd"}}
	srv := NewCapabilitiesRegistryServer(logger.Test(t), ocr3ConfigRegistry{config: config}, nil)

	reply, err := srv.ConfigForCapability(t.Context(), &registrypb.ConfigForCapabilityRequest{CapabilityID: "test@1.0.0"})
	require.NoError(t, err)
	assert.Equal(t, [][]byte{{0xab, 0xcd}, {0xab, 0xcd}}, reply.CapabilityConfig.Ocr3Configs["__default__"].Transmitters)
}
