package durableemitter

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-common/pkg/logger"
	"github.com/smartcontractkit/chainlink-common/pkg/services/servicetest"
)

// TestBuildChipOptsResourceAttributes asserts Setup's chip client options grow by
// exactly the resource-attribute header provider when ResourceAttributes is set —
// the same opt the beholder client passes (chipingress.WithResourceAttributeHeaders).
func TestBuildChipOptsResourceAttributes(t *testing.T) {
	without := len(buildChipOpts(SetupConfig{}, nil))
	with := len(buildChipOpts(SetupConfig{ResourceAttributes: map[string]string{"node_id": "n0"}}, nil))
	assert.Equal(t, without+1, with, "expected exactly one additional opt for resource attributes")
}

// TestSetupForwardsResourceAttributes proves end to end that a DurableEmitter built
// by Setup sends the whitelisted resource attributes as chainlink-resource-* gRPC
// metadata on every PublishBatch request, so chip ingress stamps them onto each
// produced record as resource_<key> Kafka headers — matching the beholder client's
// behaviour. Attributes outside chipingress's closed whitelist must not travel.
func TestSetupForwardsResourceAttributes(t *testing.T) {
	srv := &mockChipServer{}
	_, addr := startMockServer(t, srv)

	// Setup registers the process-global emitter; restore the previous one so
	// this test does not leak state into others.
	prev := GetGlobalEmitter()
	t.Cleanup(func() { SetGlobalEmitter(prev) })

	em, err := Setup(NewMemDurableEventStore(), SetupConfig{
		Endpoint:           addr,
		InsecureConnection: true,
		RetransmitEnabled:  false, // live path only; no backlog to replay
		ResourceAttributes: map[string]string{
			"node_id":      "node-0",
			"service.name": "chainlink",
			"telemetry":    "not-whitelisted",
		},
	}, logger.Test(t))
	require.NoError(t, err)
	servicetest.Run(t, em)

	require.NoError(t, em.Emit(t.Context(), []byte("payload"), "source", "test-source", "type", "test-type"))

	require.Eventually(t, func() bool {
		return srv.receivedCount() >= 1
	}, 5*time.Second, 10*time.Millisecond, "event should reach the chip server")

	md := srv.lastBatchMetadata()
	require.NotNil(t, md, "expected PublishBatch metadata to be recorded")
	assert.Equal(t, []string{"node-0"}, md.Get("chainlink-resource-node-id"))
	assert.Equal(t, []string{"chainlink"}, md.Get("chainlink-resource-service-name"))
	assert.Empty(t, md.Get("chainlink-resource-telemetry"), "non-whitelisted attribute must not travel")
}
