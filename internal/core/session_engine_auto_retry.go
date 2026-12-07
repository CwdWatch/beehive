package core

import (
	"context"
	"fmt"
	agent "github.com/csmoke66/beehive/internal/agent"
	"time"
)

type RetryStartReason struct {
	Quick       bool
	BackupModel string
}
type AutoRetryEvent struct {
	Kind          string
	Attempt       uint32
	MaxAttempts   uint32
	DelayMS       uint64
	ErrorMessage  string
	Reason        RetryStartReason
	Aborted       bool
	Success       bool
	FinalError    *string
	RestoredModel *string
}
type AuthRecovery struct {
	Retry   bool
	EndTurn string
}
type ProviderParkOutcome struct{ StatusMessage string }
type ProviderParkCallback func(*agent.AssistantMessage, string) *ProviderParkOutcome
type AuthRecoveryCallback func(*agent.AssistantMessage) AuthRecovery

// EndTurnOnAuthRejection lets the host recover credentials before retrying an auth failure.
func EndTurnOnAuthRejection(m *agent.AssistantMessage, recover AuthRecoveryCallback) *agent.AssistantMessage {
	if ProviderStreamFailureKind(m) != "auth" || recover == nil {
		return nil
	}
	result := recover(m)
	if result.Retry {
		return nil
	}
	out := *m
	out.ErrorMessage = &result.EndTurn
	return &out
}

// RunTurnWithAutoRetry is the interactive retry state machine; callbacks own attempts, waits and event delivery.
func RunTurnWithAutoRetry(ctx context.Context, policy ProviderRetryPolicy, contextWindow uint64, attempt func() (*agent.AssistantMessage, error), emit func(AutoRetryEvent) error, wait func(context.Context, time.Duration) bool, park ProviderParkCallback, auth AuthRecoveryCallback) (*agent.AssistantMessage, error) {
	retries := uint32(0)
	emitEnd := func(aborted, success bool, attempt uint32, final *string) error {
		if emit == nil {
			return nil
		}
		return emit(AutoRetryEvent{Kind: "end", Aborted: aborted, Success: success, Attempt: attempt, FinalError: final})
	}
	for {
		m, e := attempt()
		if e != nil {
			return nil, e
		}
		if m == nil {
			return nil, nil
		}
		if m.StopReason != agent.StopReasonError {
			if retries > 0 {
				if e = emitEnd(m.StopReason == agent.StopReasonAborted, true, retries, nil); e != nil {
					return nil, e
				}
			}
			return m, nil
		}
		if ctx.Err() != nil {
			msg := "Retry cancelled"
			if e = emitEnd(true, false, retries, &msg); e != nil {
				return nil, e
			}
			a := WithStopReasonAborted(*m)
			return &a, nil
		}
		nonRetry := IsAgentLifecycleFailure(m) || IsContextOverflowFailure(m, contextWindow) || IsUnsupportedToolFailure(m) || IsPermanentProviderFailureKind(ProviderStreamFailureKind(m), retries, ProviderStreamFailureStatus(m))
		if !policy.Enabled || nonRetry {
			if retries > 0 || (HasProviderStreamFailure(m) && !IsContextOverflowFailure(m, contextWindow)) {
				msg := providerRetryFinalError(m)
				if e = emitEnd(false, false, retries, &msg); e != nil {
					return nil, e
				}
			}
			return m, nil
		}
		if recovered := EndTurnOnAuthRejection(m, auth); recovered != nil {
			msg := providerRetryFinalError(recovered)
			if e = emitEnd(false, false, retries, &msg); e != nil {
				return nil, e
			}
			return recovered, nil
		}
		retries++
		ra := ProviderStreamFailureRetryAfterMS(m)
		delay := ProviderRetryDelayFor(retries, ra, ra > 0, policy)
		if delay.ExceedsCap {
			abort := fmt.Sprintf("Provider requested a %ds wait before retrying (above retry.provider.maxRetryDelayMs=%dms)", (delay.RetryAfterMS+999)/1000, policy.MaxRetryDelayMS)
			final := abort
			if ProviderStreamFailureKind(m) == "rate_limit" && park != nil {
				if outcome := park(m, abort); outcome != nil {
					final = outcome.StatusMessage
				} else {
					final += ": " + providerRetryMessage(m)
				}
			} else {
				final += ": " + providerRetryMessage(m)
			}
			if e = emitEnd(false, false, retries-1, &final); e != nil {
				return nil, e
			}
			return m, nil
		}
		if retries > policy.MaxRetries {
			msg := providerRetryFinalError(m)
			if e = emitEnd(false, false, retries-1, &msg); e != nil {
				return nil, e
			}
			return m, nil
		}
		ms := JitteredDelayMS(delay.DelayMS, RetryJitterRand01())
		if emit != nil {
			if e = emit(AutoRetryEvent{Kind: "start", Attempt: retries, MaxAttempts: policy.MaxRetries, DelayMS: ms, ErrorMessage: providerRetryFinalError(m), Reason: RetryStartReason{Quick: true}}); e != nil {
				return nil, e
			}
		}
		ok := true
		if wait == nil {
			timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				ok = false
			case <-timer.C:
			}
		} else {
			ok = wait(ctx, time.Duration(ms)*time.Millisecond)
		}
		if !ok {
			msg := "Retry cancelled"
			if e = emitEnd(true, false, retries, &msg); e != nil {
				return nil, e
			}
			a := WithStopReasonAborted(*m)
			return &a, nil
		}
	}
}
func providerRetryMessage(m *agent.AssistantMessage) string {
	if m.ErrorMessage != nil {
		return *m.ErrorMessage
	}
	return "unknown error"
}
func providerRetryFinalError(m *agent.AssistantMessage) string {
	if m.ErrorMessage != nil && *m.ErrorMessage != "" {
		return *m.ErrorMessage
	}
	return "Unknown error"
}
