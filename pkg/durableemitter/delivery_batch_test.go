package durableemitter

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	cepb "github.com/cloudevents/sdk-go/binding/format/protobuf/v2/pb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-common/pkg/beholder"
	"github.com/smartcontractkit/chainlink-common/pkg/chipingress"
)

type fakeDelivery struct {
	mu     sync.Mutex
	bodies [][]byte
	attrs  [][]any
	err    error
	closed bool
}

func (d *fakeDelivery) Emit(_ context.Context, body []byte, attrKVs ...any) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.bodies = append(d.bodies, body)
	d.attrs = append(d.attrs, attrKVs)
	return d.err
}

func (d *fakeDelivery) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	return nil
}

func testCloudEvent(body []byte) *chipingress.CloudEventPb {
	return &chipingress.CloudEventPb{
		Source: "platform",
		Type:   "workflows.v2.WorkflowExecutionStarted",
		Data:   &cepb.CloudEvent_BinaryData{BinaryData: body},
		Attributes: map[string]*cepb.CloudEventAttributeValue{
			"beholderdataschema": {
				Attr: &cepb.CloudEventAttributeValue_CeString{CeString: "schema"},
			},
			"emitter": {
				Attr: &cepb.CloudEventAttributeValue_CeString{CeString: "DurableEmitter"},
			},
		},
	}
}

func waitForDelivery(t *testing.T, emitter *deliveryBatchEmitter, event *chipingress.CloudEventPb) error {
	t.Helper()
	done := make(chan error, 1)
	require.NoError(t, emitter.QueueMessage(event, func(err error) { done <- err }))
	select {
	case err := <-done:
		return err
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for delivery")
		return nil
	}
}

func TestDeliveryBatchEmitterDelivers(t *testing.T) {
	delivery := &fakeDelivery{}
	emitter := newDeliveryBatchEmitter(delivery, SetupConfig{
		MessageBufferSize:  1,
		MaxConcurrentSends: 1,
		MaxPublishTimeout:  time.Second,
	})
	emitter.Start(t.Context())

	body := []byte("payload")
	require.NoError(t, waitForDelivery(t, emitter, testCloudEvent(body)))
	emitter.Stop()

	require.Len(t, delivery.bodies, 1)
	assert.Equal(t, body, delivery.bodies[0])
	assert.Equal(t, []any{
		beholder.AttrKeyDomain, "platform",
		beholder.AttrKeyEntity, "workflows.v2.WorkflowExecutionStarted",
		beholder.AttrKeyDataSchema, "schema",
		"emitter", "DurableEmitter",
	}, delivery.attrs[0])
	assert.True(t, delivery.closed)
}

func TestDeliveryBatchEmitterPropagatesError(t *testing.T) {
	deliveryErr := errors.New("delivery failed")
	delivery := &fakeDelivery{err: deliveryErr}
	emitter := newDeliveryBatchEmitter(delivery, SetupConfig{
		MessageBufferSize:  1,
		MaxConcurrentSends: 1,
		MaxPublishTimeout:  time.Second,
	})
	emitter.Start(t.Context())

	require.ErrorIs(t, waitForDelivery(t, emitter, testCloudEvent([]byte("payload"))), deliveryErr)
	emitter.Stop()
}

func TestDeliveryBatchEmitterRejectsUnsupportedData(t *testing.T) {
	emitter := newDeliveryBatchEmitter(&fakeDelivery{}, SetupConfig{
		MessageBufferSize:  1,
		MaxConcurrentSends: 1,
		MaxPublishTimeout:  time.Second,
	})
	emitter.Start(t.Context())

	event := testCloudEvent(nil)
	event.Data = nil
	err := waitForDelivery(t, emitter, event)
	require.Error(t, err)
	emitter.Stop()
}

func TestDeliveryBatchEmitterBufferFull(t *testing.T) {
	emitter := newDeliveryBatchEmitter(&fakeDelivery{}, SetupConfig{
		MessageBufferSize:  1,
		MaxConcurrentSends: 1,
		MaxPublishTimeout:  time.Second,
	})

	require.NoError(t, emitter.QueueMessage(testCloudEvent([]byte("one")), nil))
	require.ErrorIs(t, emitter.QueueMessage(testCloudEvent([]byte("two")), nil), errDeliveryBufferFull)
	emitter.Stop()
}
