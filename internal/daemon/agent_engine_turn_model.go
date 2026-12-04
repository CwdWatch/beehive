package daemon

import (
	"context"
	"time"
)

// RetryDelay waits for the provider backoff unless the caller cancels first.
func RetryDelay(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// TurnAttemptResult captures settled assistant output or cancellation/failure.
type TurnAttemptResult struct {
	Message any
	Err     error
	Aborted bool
}

// ClassifyTurnAttempt selects the queue-facing result classification.
func ClassifyTurnAttempt(result TurnAttemptResult) TurnResult {
	if result.Aborted {
		return TurnResult{Kind: AgentTurnAborted}
	}
	if result.Err != nil {
		return TurnResult{Kind: AgentTurnFailed, Err: result.Err.Error(), Assistant: result.Message}
	}
	if result.Message == nil {
		return TurnResult{Kind: AgentTurnAborted}
	}
	return TurnResult{Kind: AgentTurnSettled, Assistant: result.Message}
}
