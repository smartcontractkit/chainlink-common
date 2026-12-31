package remote

import (
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/smartcontractkit/chainlink-common/pkg/capabilities"
	"github.com/smartcontractkit/chainlink-common/pkg/capabilities/registry"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"
	"github.com/smartcontractkit/chainlink-protos/cre/go/values"
)

// bufnet stands in for a network entirely in memory: listen hands out a listener
// under a synthetic address, and connect dials whichever listener holds it. This
// keeps the test free of ports and sockets - and, more to the point, free of a
// go-plugin broker, which is what it is here to prove is no longer required.
type bufnet struct {
	mu  sync.Mutex
	n   int
	lis map[string]*bufconn.Listener
}

func newBufnet() *bufnet { return &bufnet{lis: map[string]*bufconn.Listener{}} }

func (b *bufnet) listen() (net.Listener, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.n++
	addr := fmt.Sprintf("bufnet-%d", b.n)
	l := bufconn.Listen(1024 * 1024)
	b.lis[addr] = l
	return addrListener{Listener: l, addr: addr}, nil
}

func (b *bufnet) connect(target string) (*grpc.ClientConn, error) {
	b.mu.Lock()
	l, ok := b.lis[target]
	b.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("no listener at %q", target)
	}
	return grpc.NewClient("passthrough:///"+target,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return l.DialContext(ctx)
		}),
	)
}

// addrListener reports the synthetic address bufnet assigned, since a bufconn
// listener's own Addr is a constant and could not tell two capabilities apart.
type addrListener struct {
	net.Listener
	addr string
}

func (l addrListener) Addr() net.Addr { return bufAddr(l.addr) }

type bufAddr string

func (a bufAddr) Network() string { return "bufnet" }
func (a bufAddr) String() string  { return string(a) }

type testTrigger struct {
	info capabilities.CapabilityInfo
	ch   chan capabilities.TriggerResponse

	mu         sync.Mutex
	registered int
	acked      []string
}

func (c *testTrigger) Info(context.Context) (capabilities.CapabilityInfo, error) {
	return c.info, nil
}

func (c *testTrigger) RegisterTrigger(context.Context, capabilities.TriggerRegistrationRequest) (<-chan capabilities.TriggerResponse, error) {
	c.mu.Lock()
	c.registered++
	c.mu.Unlock()
	return c.ch, nil
}

func (c *testTrigger) UnregisterTrigger(context.Context, capabilities.TriggerRegistrationRequest) error {
	return nil
}

func (c *testTrigger) AckEvent(_ context.Context, _, eventID, _ string) error {
	c.mu.Lock()
	c.acked = append(c.acked, eventID)
	c.mu.Unlock()
	return nil
}

// newRegistryOverBufnet serves a local registry over plain gRPC and returns a client
// for it. No broker is involved on either side.
func newRegistryOverBufnet(t *testing.T) (registry.CapabilitiesRegistry, *registry.Registry) {
	return newRegistryOverBufnetWith(t, func(tr Transport) Transport { return tr })
}

func newBufnetTransport(t *testing.T, bn *bufnet) *ListenerTransport {
	t.Helper()
	lt, err := NewListenerTransport(ListenerTransportParams{
		Lggr:    logger.Test(t),
		Listen:  bn.listen,
		Connect: bn.connect,
		// handlers log to t, so Close has to wait for them
		ServerFactory: func() *grpc.Server { return grpc.NewServer(grpc.WaitForHandlers(true)) },
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = lt.Close() })
	return lt
}

func newRegistryOverBufnetWith(t *testing.T, wrap func(Transport) Transport) (registry.CapabilitiesRegistry, *registry.Registry) {
	t.Helper()
	lggr := logger.Test(t)
	bn := newBufnet()
	transport := wrap(newBufnetTransport(t, bn))

	local := registry.NewRegistry(lggr)
	lis, err := bn.listen()
	require.NoError(t, err)

	srv := grpc.NewServer(grpc.WaitForHandlers(true))
	RegisterCapabilitiesRegistryServer(srv, lggr, local, transport)
	var wg sync.WaitGroup
	wg.Go(func() { _ = srv.Serve(lis) })
	t.Cleanup(func() {
		srv.Stop()
		wg.Wait()
	})

	cc, err := bn.connect(lis.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = cc.Close() })

	return NewCapabilitiesRegistryClient(lggr, cc, transport), local
}

func TestListenerTransport_addAndResolveTrigger(t *testing.T) {
	client, local := newRegistryOverBufnet(t)
	ctx := t.Context()

	trigger := &testTrigger{
		info: capabilities.CapabilityInfo{
			ID:             "trigger-one@1.0.0",
			CapabilityType: capabilities.CapabilityTypeTrigger,
			Description:    "a trigger",
		},
		ch: make(chan capabilities.TriggerResponse, 1),
	}

	// Add publishes the capability on this side and hands the server a target to
	// dial back on - the direction that used to need a broker connection id.
	require.NoError(t, client.Add(ctx, trigger))

	// The server-side registry now holds a wrapper reaching back over gRPC.
	stored, err := local.GetTrigger(ctx, "trigger-one@1.0.0")
	require.NoError(t, err)
	info, err := stored.Info(ctx)
	require.NoError(t, err)
	assert.Equal(t, "trigger-one@1.0.0", info.ID)
	assert.Equal(t, capabilities.CapabilityTypeTrigger, info.CapabilityType)

	// And resolving it back through the client works in the other direction.
	resolved, err := client.GetTrigger(ctx, "trigger-one@1.0.0")
	require.NoError(t, err)
	resolvedInfo, err := resolved.Info(ctx)
	require.NoError(t, err)
	assert.Equal(t, "trigger-one@1.0.0", resolvedInfo.ID)
}

func TestListenerTransport_triggerEventsFlowBack(t *testing.T) {
	client, _ := newRegistryOverBufnet(t)
	ctx := t.Context()

	trigger := &testTrigger{
		info: capabilities.CapabilityInfo{
			ID:             "trigger-two@1.0.0",
			CapabilityType: capabilities.CapabilityTypeTrigger,
		},
		ch: make(chan capabilities.TriggerResponse, 1),
	}
	require.NoError(t, client.Add(ctx, trigger))

	resolved, err := client.GetTrigger(ctx, "trigger-two@1.0.0")
	require.NoError(t, err)

	events, err := resolved.RegisterTrigger(ctx, capabilities.TriggerRegistrationRequest{TriggerID: "t1"})
	require.NoError(t, err)

	trigger.ch <- capabilities.TriggerResponse{
		Event: capabilities.TriggerEvent{TriggerType: "trigger-two", ID: "event-1"},
	}

	got := <-events
	require.NoError(t, got.Err)
	assert.Equal(t, "event-1", got.Event.ID)
}

func TestListenerTransport_list(t *testing.T) {
	client, _ := newRegistryOverBufnet(t)
	ctx := t.Context()

	for _, id := range []string{"trigger-a@1.0.0", "trigger-b@1.0.0"} {
		require.NoError(t, client.Add(ctx, &testTrigger{
			info: capabilities.CapabilityInfo{ID: id, CapabilityType: capabilities.CapabilityTypeTrigger},
			ch:   make(chan capabilities.TriggerResponse, 1),
		}))
	}

	listed, err := client.List(ctx)
	require.NoError(t, err)
	require.Len(t, listed, 2)

	var ids []string
	for _, c := range listed {
		info, err := c.Info(ctx)
		require.NoError(t, err)
		ids = append(ids, info.ID)
	}
	assert.ElementsMatch(t, []string{"trigger-a@1.0.0", "trigger-b@1.0.0"}, ids)
}

func TestListenerTransport_rejectsLegacyHandle(t *testing.T) {
	// A peer that names a capability only by the numeric handle wants a broker this
	// transport does not have, and must be told so rather than silently dialling
	// something else.
	transport, err := NewListenerTransport(ListenerTransportParams{
		Lggr:   logger.Test(t),
		Listen: newBufnet().listen,
	})
	require.NoError(t, err)
	_, err = transport.Dial(t.Context(), "Capability", func(context.Context) (Locator, error) {
		return Locator{LegacyHandle: 7}, nil
	})
	require.ErrorIs(t, err, ErrNoLegacyHandle)
}

type testAction struct {
	info capabilities.CapabilityInfo

	mu       sync.Mutex
	gotInput string
}

func (c *testAction) Info(context.Context) (capabilities.CapabilityInfo, error) {
	return c.info, nil
}

func (c *testAction) RegisterToWorkflow(context.Context, capabilities.RegisterToWorkflowRequest) error {
	return nil
}

func (c *testAction) UnregisterFromWorkflow(context.Context, capabilities.UnregisterFromWorkflowRequest) error {
	return nil
}

func (c *testAction) Execute(_ context.Context, req capabilities.CapabilityRequest) (capabilities.CapabilityResponse, error) {
	in, err := req.Inputs.Underlying["in"].Unwrap()
	if err != nil {
		return capabilities.CapabilityResponse{}, err
	}
	c.mu.Lock()
	c.gotInput = in.(string)
	c.mu.Unlock()

	out, err := values.NewMap(map[string]any{"out": "echo:" + in.(string)})
	if err != nil {
		return capabilities.CapabilityResponse{}, err
	}
	return capabilities.CapabilityResponse{Value: out}, nil
}

func TestListenerTransport_executeAction(t *testing.T) {
	client, _ := newRegistryOverBufnet(t)
	ctx := t.Context()

	action := &testAction{info: capabilities.CapabilityInfo{
		ID:             "action-one@1.0.0",
		CapabilityType: capabilities.CapabilityTypeAction,
	}}
	require.NoError(t, client.Add(ctx, action))

	resolved, err := client.GetExecutable(ctx, "action-one@1.0.0")
	require.NoError(t, err)

	inputs, err := values.NewMap(map[string]any{"in": "hello"})
	require.NoError(t, err)

	resp, err := resolved.Execute(ctx, capabilities.CapabilityRequest{Inputs: inputs})
	require.NoError(t, err)

	got, err := resp.Value.Underlying["out"].Unwrap()
	require.NoError(t, err)
	assert.Equal(t, "echo:hello", got)

	action.mu.Lock()
	defer action.mu.Unlock()
	assert.Equal(t, "hello", action.gotInput, "the request reached the capability itself")
}

func TestListenerTransport_getBaseCapability(t *testing.T) {
	client, _ := newRegistryOverBufnet(t)
	ctx := t.Context()

	require.NoError(t, client.Add(ctx, &testAction{info: capabilities.CapabilityInfo{
		ID:             "action-two@1.0.0",
		CapabilityType: capabilities.CapabilityTypeAction,
	}}))

	got, err := client.Get(ctx, "action-two@1.0.0")
	require.NoError(t, err)
	info, err := got.Info(ctx)
	require.NoError(t, err)
	assert.Equal(t, "action-two@1.0.0", info.ID)
}

// servingTransport records which published capabilities are still being served.
type servingTransport struct {
	Transport

	mu      sync.Mutex
	serving map[string]int
}

func (t *servingTransport) Publish(name string, register func(*grpc.Server)) (Locator, io.Closer, error) {
	loc, res, err := t.Transport.Publish(name, register)
	if err != nil {
		return loc, res, err
	}
	t.mu.Lock()
	t.serving[name]++
	t.mu.Unlock()
	return loc, closeFunc(func() error {
		t.mu.Lock()
		t.serving[name]--
		t.mu.Unlock()
		return res.Close()
	}), nil
}

func (t *servingTransport) servingCount(name string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.serving[name]
}

func newRegistryWithServingTransport(t *testing.T) (registry.CapabilitiesRegistry, *registry.Registry, *servingTransport) {
	st := &servingTransport{serving: map[string]int{}}
	client, local := newRegistryOverBufnetWith(t, func(tr Transport) Transport {
		st.Transport = tr
		return st
	})
	return client, local, st
}

func TestListenerTransport_removeStopsServing(t *testing.T) {
	client, _, st := newRegistryWithServingTransport(t)
	ctx := t.Context()

	id := "action-three@1.0.0"
	require.NoError(t, client.Add(ctx, &testAction{info: capabilities.CapabilityInfo{
		ID:             id,
		CapabilityType: capabilities.CapabilityTypeAction,
	}}))
	require.Equal(t, 1, st.servingCount(id))

	require.NoError(t, client.Remove(ctx, id))

	assert.Equal(t, 0, st.servingCount(id))
}

func TestListenerTransport_rejectedAddStopsServingDuplicate(t *testing.T) {
	client, _, st := newRegistryWithServingTransport(t)
	ctx := t.Context()

	id := "action-dup@1.0.0"
	action := &testAction{info: capabilities.CapabilityInfo{ID: id, CapabilityType: capabilities.CapabilityTypeAction}}
	require.NoError(t, client.Add(ctx, action))
	require.Error(t, client.Add(ctx, action))

	assert.Equal(t, 1, st.servingCount(id), "only the rejected duplicate is closed")
}

func TestListenerTransport_serverRemoveClosesEveryPublication(t *testing.T) {
	client, local, st := newRegistryWithServingTransport(t)
	ctx := t.Context()

	id := "action-local@1.0.0"
	require.NoError(t, local.Add(ctx, &testAction{info: capabilities.CapabilityInfo{
		ID:             id,
		CapabilityType: capabilities.CapabilityTypeAction,
	}}))

	for range 2 {
		_, err := client.Get(ctx, id)
		require.NoError(t, err)
		_, err = client.GetExecutable(ctx, id)
		require.NoError(t, err)
		_, err = client.List(ctx)
		require.NoError(t, err)
	}
	assert.Equal(t, 6, st.servingCount(id), "every lookup is served on its own")

	require.NoError(t, client.Remove(ctx, id))
	assert.Equal(t, 0, st.servingCount(id))
}

func TestListenerTransport_clientRemoveStopsServingWhenRemoteFails(t *testing.T) {
	client, _, st := newRegistryWithServingTransport(t)

	id := "action-four@1.0.0"
	require.NoError(t, client.Add(t.Context(), &testAction{info: capabilities.CapabilityInfo{
		ID:             id,
		CapabilityType: capabilities.CapabilityTypeAction,
	}}))
	require.Equal(t, 1, st.servingCount(id))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.Error(t, client.Remove(ctx, id))

	assert.Equal(t, 0, st.servingCount(id))
}

func TestListenerTransport_closeStopsEverythingPublished(t *testing.T) {
	bn := newBufnet()
	lt := newBufnetTransport(t, bn)
	ctx := t.Context()

	action := &testAction{info: capabilities.CapabilityInfo{ID: "action-five@1.0.0", CapabilityType: capabilities.CapabilityTypeAction}}
	loc, _, err := lt.Publish("action", func(s *grpc.Server) {
		RegisterCapabilityServer(s, logger.Test(t), action, capabilities.CapabilityTypeAction)
	})
	require.NoError(t, err)

	conn, err := lt.Dial(ctx, "action", func(context.Context) (Locator, error) { return loc, nil })
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	c := NewBaseCapabilityClient(logger.Test(t), conn)
	_, err = c.Info(ctx)
	require.NoError(t, err)

	require.NoError(t, lt.Close())

	_, err = c.Info(ctx)
	require.Error(t, err, "capability still served after the transport closed")
	_, _, err = lt.Publish("late", func(*grpc.Server) {})
	require.ErrorIs(t, err, ErrTransportClosed)
}
