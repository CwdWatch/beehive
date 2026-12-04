package core

import (
	"context"
	agent "github.com/csmoke66/beehive/internal/agent"
	"testing"
	"time"
)

func TestAutoRetryEndsSuccessfullyAfterRetry(t *testing.T) {
	count := 0
	events := []AutoRetryEvent{}
	p := ProviderRetryPolicy{Enabled: true, MaxRetries: 1, BaseDelayMS: 1, MaxRetryDelayMS: 100, MaxDelayMS: 100}
	attempt := func() (*agent.AssistantMessage, error) {
		count++
		if count == 1 {
			return &agent.AssistantMessage{StopReason: agent.StopReasonError, ErrorMessage: ptrString("provider failed"), Diagnostics: []agent.AssistantMessageDiagnostic{{Kind: "provider_stream_failure", Details: map[string]any{"kind": "network"}}}}, nil
		}
		return &agent.AssistantMessage{StopReason: agent.StopReasonStop}, nil
	}
	got, e := RunTurnWithAutoRetry(context.Background(), p, 0, attempt, func(e AutoRetryEvent) error { events = append(events, e); return nil }, func(context.Context, time.Duration) bool { return true }, nil, nil)
	if e != nil || got == nil || count != 2 {
		t.Fatalf("got=%v count=%d err=%v", got, count, e)
	}
	if len(events) != 2 || events[0].Kind != "start" || events[1].Kind != "end" || !events[1].Success {
		t.Fatalf("events=%#v", events)
	}
}
func ptrString(s string) *string { return &s }
