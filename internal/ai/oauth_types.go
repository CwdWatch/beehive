package ai

import (
	"context"
	"time"
)

const OAuthLoginCancelled = LoginCancelled
const OAuthCancelPollInterval = 250 * time.Millisecond

func NowMS() int64 { return time.Now().UnixMilli() }
func CancelAwareSleep(ctx context.Context, isCancelled func() bool, d time.Duration) error {
	deadline := time.Now().Add(d)
	ticker := time.NewTicker(OAuthCancelPollInterval)
	defer ticker.Stop()
	for {
		if isCancelled != nil && isCancelled() {
			return context.Canceled
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil
		}
		if remaining < OAuthCancelPollInterval {
			timer := time.NewTimer(remaining)
			select {
			case <-timer.C:
				return nil
			case <-ctx.Done():
				if !timer.Stop() {
					<-timer.C
				}
				return ctx.Err()
			case <-ticker.C:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
			}
			continue
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
