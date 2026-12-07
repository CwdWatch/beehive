package core

import (
	"context"
	"testing"
	"time"

	agent "github.com/csmoke66/beehive/internal/agent"
)

func TestProviderRetryDelayHonorsRetryAfterAndCap(t *testing.T) {
	p := ProviderRetryPolicy{Enabled: true, MaxRetries: 3, BaseDelayMS: 100, MaxRetryDelayMS: 500, MaxDelayMS: 1000}
	if got := ProviderRetryDelayFor(2, 350, true, p); got.DelayMS != 350 || got.ExceedsCap {
		t.Fatalf("delay %#v", got)
	}
	if got := ProviderRetryDelayFor(1, 501, true, p); !got.ExceedsCap || got.RetryAfterMS != 501 {
		t.Fatalf("cap %#v", got)
	}
}

func TestProviderFailureIntegerDetails(t *testing.T) {
	message := &agent.AssistantMessage{Diagnostics: []agent.AssistantMessageDiagnostic{{Kind: "provider_stream_failure", Details: map[string]any{"kind": "overloaded", "status": 529, "retryAfterMs": 61000}}}}
	if got := ProviderStreamFailureStatus(message); got != 529 {
		t.Errorf("status = %d, want 529", got)
	}
	if got := ProviderStreamFailureRetryAfterMS(message); got != 61000 {
		t.Errorf("retry-after = %d, want 61000", got)
	}
}

func TestProviderRetryStopsForContextOverflow(t *testing.T) {
	message := "prompt is too long"
	failure := &agent.AssistantMessage{Content: []agent.AssistantContent{}, StopReason: agent.StopReasonError, ErrorMessage: &message,
		Diagnostics: []agent.AssistantMessageDiagnostic{{Kind: "provider_stream_failure", Details: map[string]any{"kind": "network"}}}}
	attempts, waits, events := 0, 0, 0
	got, err := RunTurnWithAutoRetry(context.Background(), ProviderRetryPolicy{Enabled: true, MaxRetries: 1}, 1000,
		func() (*agent.AssistantMessage, error) { attempts++; return failure, nil },
		func(AutoRetryEvent) error { events++; return nil },
		func(context.Context, time.Duration) bool { waits++; return true }, nil, nil)
	if err != nil || got != failure || attempts != 1 || waits != 0 || events != 0 {
		t.Fatalf("got=%v err=%v attempts=%d waits=%d events=%d", got, err, attempts, waits, events)
	}
}
