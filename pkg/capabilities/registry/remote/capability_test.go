package remote

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-common/pkg/capabilities/pb"
)

func TestForwardTriggerResponsesToChannel_canceledClosesWithoutError(t *testing.T) {
	// the error used to be sent only some of the time, so one iteration is not enough
	for range 100 {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			ch, err := forwardTriggerResponsesToChannel(ctx, func() (*pb.TriggerResponseMessage, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			})
			require.NoError(t, err)

			go func() {
				synctest.Wait() // for the read below to block
				cancel()
			}()

			resp, isOpen := <-ch
			require.False(t, isOpen, "unexpected response: %v", resp)
		})
	}
}
