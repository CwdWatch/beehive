package core

import (
	"context"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestProviderFailoverSwitchesAfterPerProviderBudget(t *testing.T) {
	attempts := 0
	var events []AutoRetryEvent
	var switched agent.Model
	primary := "openai/gpt-4.1"
	got, err := RunTurnWithProviderFailover(
		context.Background(),
		ProviderRetryPolicy{Enabled: true, MaxRetries: 1, BaseDelayMS: 1, MaxRetryDelayMS: 100, MaxDelayMS: 100},
		ProviderFailoverPolicy{Enabled: true, MaxRetries: 1, BaseDelayMS: 1, MaxDelayMS: 100},
		[]agent.Model{{Provider: "anthropic", ID: "claude"}}, 0,
		func() (*agent.AssistantMessage, error) {
			attempts++
			if attempts < 3 {
				return &agent.AssistantMessage{StopReason: agent.StopReasonError, ErrorMessage: ptrString("provider failed"), Diagnostics: []agent.AssistantMessageDiagnostic{{Kind: "provider_stream_failure", Details: map[string]any{"kind": "network"}}}}, nil
			}
			return &agent.AssistantMessage{StopReason: agent.StopReasonStop}, nil
		},
		func(e AutoRetryEvent) { events = append(events, e) },
		func(context.Context, time.Duration) bool { return true },
		func(m agent.Model) error { switched = m; return nil },
		func() (*string, error) { return &primary, nil },
	)
	if err != nil || got == nil || attempts != 3 {
		t.Fatalf("got=%v attempts=%d err=%v", got, attempts, err)
	}
	if switched.Provider != "anthropic" || switched.ID != "claude" {
		t.Fatalf("switched model=%#v", switched)
	}
	if len(events) != 3 || events[0].Kind != "start" || !events[0].Reason.Quick || events[1].Kind != "start" || events[1].Reason.BackupModel != "anthropic/claude" || events[2].Kind != "end" || !events[2].Success || events[2].RestoredModel == nil || *events[2].RestoredModel != primary {
		t.Fatalf("events=%#v", events)
	}
}

func TestFailoverRestoresBeforeParkingQuotaFailure(t *testing.T) {
	var calls []string
	attempts := 0
	_, err := RunTurnWithProviderFailover(
		context.Background(),
		ProviderRetryPolicy{MaxRetryDelayMS: 100},
		ProviderFailoverPolicy{Enabled: true, MaxRetries: 1, BaseDelayMS: 1, MaxDelayMS: 100},
		[]agent.Model{{Provider: "backup", ID: "model"}}, 0,
		func() (*agent.AssistantMessage, error) {
			attempts++
			details := map[string]any{"kind": "network"}
			if attempts == 3 {
				details = map[string]any{"kind": "rate_limit", "retryAfterMs": uint64(101)}
			}
			return &agent.AssistantMessage{StopReason: agent.StopReasonError, ErrorMessage: ptrString("failed"), Diagnostics: []agent.AssistantMessageDiagnostic{{Kind: "provider_stream_failure", Details: details}}}, nil
		},
		nil, func(context.Context, time.Duration) bool { return true },
		func(agent.Model) error { calls = append(calls, "switch"); return nil },
		func() (*string, error) { calls = append(calls, "restore"); return nil, nil },
		ProviderFailoverHooks{Park: func(*agent.AssistantMessage, string) *ProviderParkOutcome {
			calls = append(calls, "park")
			return &ProviderParkOutcome{StatusMessage: "parked"}
		}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 3 || calls[0] != "switch" || calls[1] != "restore" || calls[2] != "park" {
		t.Fatalf("callback order = %v; want [switch restore park]", calls)
	}
}
