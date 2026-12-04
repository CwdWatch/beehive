package daemon

import (
	"context"
	"time"
)

const (
	AcceptBackoff                      = time.Second
	AcceptGiveUpAfter           uint32 = 60
	AcceptRecoverableStormAfter uint32 = 8
)

// AcceptRetryDelay yields once for each error and returns false if shutdown interrupts it.
func AcceptRetryDelay(ctx context.Context) bool {
	timer := time.NewTimer(AcceptBackoff)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
