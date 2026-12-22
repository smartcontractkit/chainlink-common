package remote

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/smartcontractkit/chainlink-common/pkg/capabilities"
	"github.com/smartcontractkit/chainlink-common/pkg/capabilities/pb"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"
)

type fakeTriggerGRPC struct {
	pb.TriggerExecutableClient
	register func(ctx context.Context) (grpc.ServerStreamingClient[pb.TriggerResponseMessage], error)
}

func (f *fakeTriggerGRPC) RegisterTrigger(ctx context.Context, _ *pb.TriggerRegistrationRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[pb.TriggerResponseMessage], error) {
	return f.register(ctx)
}

type ackThenBlockStream struct {
	grpc.ClientStream
	ctx   context.Context
	acked bool
}

func (s *ackThenBlockStream) Recv() (*pb.TriggerResponseMessage, error) {
	if !s.acked {
		s.acked = true
		return &pb.TriggerResponseMessage{Message: &pb.TriggerResponseMessage_Ack{Ack: &emptypb.Empty{}}}, nil
	}
	<-s.ctx.Done()
	return nil, s.ctx.Err()
}

func newTestTriggerClient(f *fakeTriggerGRPC) *triggerExecutableClient {
	return &triggerExecutableClient{grpc: f, lggr: logger.Nop(), cancelFuncs: map[string]func(){}}
}

func TestRegisterTrigger_CallerCancellationAbortsSetup(t *testing.T) {
	c := newTestTriggerClient(&fakeTriggerGRPC{register: func(ctx context.Context) (grpc.ServerStreamingClient[pb.TriggerResponseMessage], error) {
		<-ctx.Done() // a dead plugin: setup never completes on its own
		return nil, ctx.Err()
	}})

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		_, err := c.RegisterTrigger(ctx, capabilities.TriggerRegistrationRequest{TriggerID: "t"})
		done <- err
	}()

	select {
	case err := <-done:
		require.Error(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("RegisterTrigger did not return after the caller's context expired")
	}
}

func TestRegisterTrigger_StreamOutlivesCallerAfterAck(t *testing.T) {
	var streamCtx context.Context
	c := newTestTriggerClient(&fakeTriggerGRPC{register: func(ctx context.Context) (grpc.ServerStreamingClient[pb.TriggerResponseMessage], error) {
		streamCtx = ctx
		return &ackThenBlockStream{ctx: ctx}, nil
	}})

	ctx, cancel := context.WithCancel(context.Background())
	ch, err := c.RegisterTrigger(ctx, capabilities.TriggerRegistrationRequest{TriggerID: "t"})
	require.NoError(t, err)
	require.NotNil(t, ch)

	cancel()
	time.Sleep(50 * time.Millisecond)
	assert.NoError(t, streamCtx.Err(), "stream must survive cancellation of the caller's context once acked")

	c.mu.Lock()
	stop := c.cancelFuncs["t"]
	c.mu.Unlock()
	stop()
	assert.Error(t, streamCtx.Err())
}

type recordingTrigger struct {
	capabilities.TriggerExecutable
	unregistered chan string
}

func (r *recordingTrigger) RegisterTrigger(context.Context, capabilities.TriggerRegistrationRequest) (<-chan capabilities.TriggerResponse, error) {
	return make(chan capabilities.TriggerResponse), nil
}

func (r *recordingTrigger) UnregisterTrigger(_ context.Context, req capabilities.TriggerRegistrationRequest) error {
	r.unregistered <- req.TriggerID
	return nil
}

type cancelledServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *cancelledServerStream) Context() context.Context { return s.ctx }

func (s *cancelledServerStream) Send(*pb.TriggerResponseMessage) error { return s.ctx.Err() }

func TestTriggerServer_UnregistersWhenAckCannotBeSent(t *testing.T) {
	impl := &recordingTrigger{unregistered: make(chan string, 1)}
	srv := newTriggerExecutableServer(logger.Nop(), impl)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the client gave up before the ACK went out

	err := srv.RegisterTrigger(pb.TriggerRegistrationRequestToProto(capabilities.TriggerRegistrationRequest{TriggerID: "t"}), &cancelledServerStream{ctx: ctx})
	require.Error(t, err)

	select {
	case id := <-impl.unregistered:
		assert.Equal(t, "t", id)
	default:
		t.Fatal("trigger registered in the plugin was not unregistered")
	}
}
