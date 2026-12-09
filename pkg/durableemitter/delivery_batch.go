package durableemitter

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/smartcontractkit/chainlink-common/pkg/beholder"
	"github.com/smartcontractkit/chainlink-common/pkg/chipingress"
)

var errDeliveryBufferFull = errors.New("durable emitter delivery buffer is full")

type deliveryBatchEmitter struct {
	delivery Delivery
	ch       chan deliveryMessage
	timeout  time.Duration
	workers  int

	mu     sync.RWMutex
	closed bool
	wg     sync.WaitGroup
}

type deliveryMessage struct {
	event    *chipingress.CloudEventPb
	callback func(error)
}

func newDeliveryBatchEmitter(delivery Delivery, cfg SetupConfig) *deliveryBatchEmitter {
	workers := cfg.MaxConcurrentSends
	if workers <= 0 {
		workers = 4
	}
	bufferSize := cfg.MessageBufferSize
	if bufferSize <= 0 {
		bufferSize = 10_000
	}
	timeout := cfg.MaxPublishTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return &deliveryBatchEmitter{
		delivery: delivery,
		ch:       make(chan deliveryMessage, bufferSize),
		timeout:  timeout,
		workers:  workers,
	}
}

func (b *deliveryBatchEmitter) Start(context.Context) {
	for i := 0; i < b.workers; i++ {
		b.wg.Add(1)
		go b.work()
	}
}

func (b *deliveryBatchEmitter) QueueMessage(event *chipingress.CloudEventPb, callback func(error)) error {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return errors.New("durable emitter delivery is stopped")
	}
	select {
	case b.ch <- deliveryMessage{event: event, callback: callback}:
		return nil
	default:
		return errDeliveryBufferFull
	}
}

func (b *deliveryBatchEmitter) Stop() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	close(b.ch)
	b.mu.Unlock()

	b.wg.Wait()
	_ = b.delivery.Close()
}

func (b *deliveryBatchEmitter) work() {
	defer b.wg.Done()
	for msg := range b.ch {
		err := b.deliver(msg.event)
		if msg.callback != nil {
			msg.callback(err)
		}
	}
}

func (b *deliveryBatchEmitter) deliver(event *chipingress.CloudEventPb) error {
	body, attrs, err := cloudEventDelivery(event)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), b.timeout)
	defer cancel()
	return b.delivery.Emit(ctx, body, attrs...)
}

func cloudEventDelivery(event *chipingress.CloudEventPb) ([]byte, []any, error) {
	var body []byte
	switch {
	case event.GetBinaryData() != nil:
		body = event.GetBinaryData()
	case event.GetTextData() != "":
		body = []byte(event.GetTextData())
	case event.GetProtoData() != nil:
		body = event.GetProtoData().GetValue()
	default:
		return nil, nil, fmt.Errorf("unsupported cloud event data type %T", event.Data)
	}

	attrs := []any{
		beholder.AttrKeyDomain, event.GetSource(),
		beholder.AttrKeyEntity, event.GetType(),
	}
	if v := event.GetAttributes()["beholderdataschema"]; v != nil {
		if schema := v.GetCeString(); schema != "" {
			attrs = append(attrs, beholder.AttrKeyDataSchema, schema)
		}
	}
	if v := event.GetAttributes()["emitter"]; v != nil {
		if emitter := v.GetCeString(); emitter != "" {
			attrs = append(attrs, "emitter", emitter)
		}
	}
	if v := event.GetAttributes()["idempotencykey"]; v != nil {
		if key := v.GetCeString(); key != "" {
			attrs = append(attrs, "idempotencykey", key)
		}
	}
	return body, attrs, nil
}
