package daemon

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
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

func TestClassifyTurnAttemptUsesAssistantStopReason(t *testing.T) {
	errorText := "provider rejected the request"
	message := agent.AssistantMessage{StopReason: agent.StopReasonError, ErrorMessage: &errorText}
	got := ClassifyTurnAttempt(TurnAttemptResult{Message: message})
	want := TurnResult{Kind: AgentTurnFailed, Err: errorText, Assistant: message}
	if got.Kind != want.Kind || got.Err != want.Err || !reflect.DeepEqual(got.Assistant, want.Assistant) {
		t.Fatalf("classification = %#v, want %#v", got, want)
	}
	aborted := agent.AssistantMessage{StopReason: agent.StopReasonAborted}
	if got := ClassifyTurnAttempt(TurnAttemptResult{Message: &aborted}); got.Kind != AgentTurnAborted {
		t.Fatalf("aborted classification = %#v", got)
	}
}
