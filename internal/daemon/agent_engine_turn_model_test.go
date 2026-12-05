package daemon

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRetryDelayCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := RetryDelay(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("RetryDelay error = %v, want context.Canceled", err)
	}
}

func TestClassifyTurnAttemptPreservesFailureAssistant(t *testing.T) {
	message := "partial"
	got := ClassifyTurnAttempt(TurnAttemptResult{Message: message, Err: errors.New("provider failed")})
	if got.Kind != AgentTurnFailed || got.Err != "provider failed" || got.Assistant != message {
		t.Fatalf("classification = %#v", got)
	}
}
