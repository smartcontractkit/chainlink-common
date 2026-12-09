package durableemitter

import (
	"context"
	"errors"

	"github.com/smartcontractkit/chainlink-common/pkg/chipingress"
)

var errNoBatchEmitter = errors.New("durable emitter has no batch emitter")

type routedBatchEmitter struct {
	delivery BatchEmitter
	chip     BatchEmitter
}

func newRoutedBatchEmitter(delivery, chip BatchEmitter) *routedBatchEmitter {
	return &routedBatchEmitter{delivery: delivery, chip: chip}
}

func (b *routedBatchEmitter) QueueMessage(event *chipingress.CloudEventPb, callback func(error)) error {
	if isBeholderDelivery(event) {
		if b.delivery != nil {
			return b.delivery.QueueMessage(event, callback)
		}
	} else if b.chip != nil {
		return b.chip.QueueMessage(event, callback)
	}
	if b.chip != nil {
		return b.chip.QueueMessage(event, callback)
	}
	if b.delivery != nil {
		return b.delivery.QueueMessage(event, callback)
	}
	return errNoBatchEmitter
}

func (b *routedBatchEmitter) Start(ctx context.Context) {
	if b.delivery != nil {
		b.delivery.Start(ctx)
	}
	if b.chip != nil {
		b.chip.Start(ctx)
	}
}

func (b *routedBatchEmitter) Stop() {
	if b.delivery != nil {
		b.delivery.Stop()
	}
	if b.chip != nil {
		b.chip.Stop()
	}
}

func isBeholderDelivery(event *chipingress.CloudEventPb) bool {
	if v := event.GetAttributes()["beholderdestination"]; v != nil {
		return v.GetCeString() == "beholder"
	}
	return false
}
