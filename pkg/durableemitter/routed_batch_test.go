package durableemitter

import (
	"context"
	"sync"
	"testing"

	cepb "github.com/cloudevents/sdk-go/binding/format/protobuf/v2/pb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-common/pkg/chipingress"
)

type fakeBatchEmitter struct {
	mu      sync.Mutex
	events  []*chipingress.CloudEventPb
	started bool
	stopped bool
}

func (f *fakeBatchEmitter) QueueMessage(event *chipingress.CloudEventPb, callback func(error)) error {
	f.mu.Lock()
	f.events = append(f.events, event)
	f.mu.Unlock()
	if callback != nil {
		callback(nil)
	}
	return nil
}

func (f *fakeBatchEmitter) Start(context.Context) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = true
}

func (f *fakeBatchEmitter) Stop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = true
}

func (f *fakeBatchEmitter) snapshot() ([]*chipingress.CloudEventPb, bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.events, f.started, f.stopped
}

func TestRoutedBatchEmitter(t *testing.T) {
	delivery := &fakeBatchEmitter{}
	chip := &fakeBatchEmitter{}
	router := newRoutedBatchEmitter(delivery, chip)
	router.Start(t.Context())

	workflow := testCloudEvent([]byte("workflow"))
	workflow.Attributes["beholderdestination"] = &cepb.CloudEventAttributeValue{
		Attr: &cepb.CloudEventAttributeValue_CeString{CeString: "beholder"},
	}
	other := testCloudEvent([]byte("other"))

	require.NoError(t, router.QueueMessage(workflow, nil))
	require.NoError(t, router.QueueMessage(other, nil))

	deliveryEvents, deliveryStarted, deliveryStopped := delivery.snapshot()
	require.Len(t, deliveryEvents, 1)
	assert.Same(t, workflow, deliveryEvents[0])
	assert.True(t, deliveryStarted)
	assert.False(t, deliveryStopped)

	chipEvents, chipStarted, chipStopped := chip.snapshot()
	require.Len(t, chipEvents, 1)
	assert.Same(t, other, chipEvents[0])
	assert.True(t, chipStarted)
	assert.False(t, chipStopped)

	router.Stop()

	_, _, deliveryStopped = delivery.snapshot()
	_, _, chipStopped = chip.snapshot()
	assert.True(t, deliveryStopped)
	assert.True(t, chipStopped)
}
