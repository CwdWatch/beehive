package core

import (
	"context"
	agent "github.com/csmoke66/beehive/internal/agent"
	"reflect"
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

func TestAutoRetryCompletionEvents(t *testing.T) {
	failure := &agent.AssistantMessage{StopReason: agent.StopReasonError, ErrorMessage: ptrString("down"), Diagnostics: []agent.AssistantMessageDiagnostic{{Kind: "provider_stream_failure", Details: map[string]any{"kind": "network"}}}}
	cancelled := "Retry cancelled"
	down := "down"
	for _, tc := range []struct {
		name         string
		maxRetries   uint32
		cancelBefore bool
		waitOK       bool
		wantCalls    int
		wantStop     agent.StopReason
		wantEvents   []AutoRetryEvent
	}{
		{name: "cancelled before retry", maxRetries: 1, cancelBefore: true, wantCalls: 1, wantStop: agent.StopReasonAborted, wantEvents: []AutoRetryEvent{{Kind: "end", Aborted: true, FinalError: &cancelled}}},
		{name: "cancelled during wait", maxRetries: 1, wantCalls: 1, wantStop: agent.StopReasonAborted, wantEvents: []AutoRetryEvent{{Kind: "start", Attempt: 1, MaxAttempts: 1, ErrorMessage: "down", Reason: RetryStartReason{Quick: true}}, {Kind: "end", Attempt: 1, Aborted: true, FinalError: &cancelled}}},
		{name: "zero budget", waitOK: true, wantCalls: 1, wantStop: agent.StopReasonError, wantEvents: []AutoRetryEvent{{Kind: "end", FinalError: &down}}},
		{name: "budget exhausted", maxRetries: 1, waitOK: true, wantCalls: 2, wantStop: agent.StopReasonError, wantEvents: []AutoRetryEvent{{Kind: "start", Attempt: 1, MaxAttempts: 1, ErrorMessage: "down", Reason: RetryStartReason{Quick: true}}, {Kind: "end", Attempt: 1, FinalError: &down}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancelBefore {
				cancel()
			}
			calls := 0
			var events []AutoRetryEvent
			got, err := RunTurnWithAutoRetry(ctx, ProviderRetryPolicy{Enabled: true, MaxRetries: tc.maxRetries}, 0,
				func() (*agent.AssistantMessage, error) { calls++; return failure, nil },
				func(event AutoRetryEvent) error { events = append(events, event); return nil },
				func(context.Context, time.Duration) bool { return tc.waitOK }, nil, nil)
			if err != nil || got == nil || got.StopReason != tc.wantStop || calls != tc.wantCalls || !reflect.DeepEqual(events, tc.wantEvents) {
				t.Fatalf("got=%+v err=%v calls=%d events=%+v; want stop=%v calls=%d events=%+v", got, err, calls, events, tc.wantStop, tc.wantCalls, tc.wantEvents)
			}
		})
	}
}

func TestAutoRetryParksOverCapBeforeBudgetExhaustion(t *testing.T) {
	failure := &agent.AssistantMessage{StopReason: agent.StopReasonError, ErrorMessage: ptrString("quota"), Diagnostics: []agent.AssistantMessageDiagnostic{{Kind: "provider_stream_failure", Details: map[string]any{"kind": "rate_limit", "retryAfterMs": uint64(2000)}}}}
	status := "parked"
	abort := "Provider requested a 2s wait before retrying (above retry.provider.maxRetryDelayMs=1000ms)"
	var events []AutoRetryEvent
	parkCalls := 0
	got, err := RunTurnWithAutoRetry(context.Background(), ProviderRetryPolicy{Enabled: true, MaxRetryDelayMS: 1000}, 0,
		func() (*agent.AssistantMessage, error) { return failure, nil },
		func(event AutoRetryEvent) error { events = append(events, event); return nil }, nil,
		func(message *agent.AssistantMessage, reason string) *ProviderParkOutcome {
			parkCalls++
			if message != failure || reason != abort {
				t.Fatalf("park message=%+v reason=%q", message, reason)
			}
			return &ProviderParkOutcome{StatusMessage: status}
		}, nil)
	want := []AutoRetryEvent{{Kind: "end", FinalError: &status}}
	if err != nil || got != failure || parkCalls != 1 || !reflect.DeepEqual(events, want) {
		t.Fatalf("got=%+v err=%v parkCalls=%d events=%+v", got, err, parkCalls, events)
	}
}

func TestAutoRetryHandsProviderOverflowToCompaction(t *testing.T) {
	responses := []*agent.AssistantMessage{
		{StopReason: agent.StopReasonError, Diagnostics: []agent.AssistantMessageDiagnostic{{Kind: "provider_stream_failure", Details: map[string]any{"kind": "network"}}}},
		{StopReason: agent.StopReasonError, ErrorMessage: ptrString("request rejected"), Diagnostics: []agent.AssistantMessageDiagnostic{{Kind: "provider_stream_failure", Details: map[string]any{"kind": "network", "status": uint64(413)}}}},
	}
	calls := 0
	var events []AutoRetryEvent
	got, err := RunTurnWithAutoRetry(context.Background(), ProviderRetryPolicy{Enabled: true, MaxRetries: 2}, 1000,
		func() (*agent.AssistantMessage, error) {
			if calls >= len(responses) {
				t.Fatal("retried overflow instead of handing it to compaction")
			}
			m := responses[calls]
			calls++
			return m, nil
		},
		func(event AutoRetryEvent) error { events = append(events, event); return nil },
		func(context.Context, time.Duration) bool { return true }, nil, nil)
	final := "request rejected"
	want := []AutoRetryEvent{{Kind: "start", Attempt: 1, MaxAttempts: 2, ErrorMessage: "Unknown error", Reason: RetryStartReason{Quick: true}}, {Kind: "end", Attempt: 1, FinalError: &final}}
	if err != nil || got != responses[1] || calls != 2 || !reflect.DeepEqual(events, want) {
		t.Fatalf("got=%+v err=%v calls=%d events=%+v", got, err, calls, events)
	}
}
