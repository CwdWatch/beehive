package core

import (
	"context"
	"fmt"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
)

type ProviderFailoverPolicy struct {
	Enabled     bool
	MaxRetries  uint32
	BaseDelayMS uint64
	MaxDelayMS  uint64
}

var DefaultProviderFailoverPolicy = ProviderFailoverPolicy{Enabled: true, MaxRetries: 3, BaseDelayMS: 1000, MaxDelayMS: 30000}

const MaxTotalProviderRetries uint32 = 8

type ProviderFailoverHooks struct {
	Park         ProviderParkCallback
	AuthRecovery AuthRecoveryCallback
}

// FailoverRetryDelay computes the per-provider schedule while retaining the quick-retry server cap.
func FailoverRetryDelay(attempt uint32, retryAfterMS uint64, hasRetryAfter bool, p ProviderFailoverPolicy, serverWaitCapMS uint64) ProviderRetryDelay {
	return ProviderRetryDelayFor(attempt, retryAfterMS, hasRetryAfter, ProviderRetryPolicy{Enabled: true, MaxRetries: p.MaxRetries, BaseDelayMS: p.BaseDelayMS, MaxRetryDelayMS: serverWaitCapMS, MaxDelayMS: p.MaxDelayMS})
}

// RunTurnWithProviderFailover runs one turn across configured providers in order. Each candidate
// receives its own bounded retry budget; reaching that budget switches immediately.
func RunTurnWithProviderFailover(ctx context.Context, quick ProviderRetryPolicy, failover ProviderFailoverPolicy, candidates []agent.Model, contextWindow uint64, attempt func() (*agent.AssistantMessage, error), emit func(AutoRetryEvent), wait func(context.Context, time.Duration) bool, switchTo func(agent.Model) error, restore func() (*string, error), hooks ...ProviderFailoverHooks) (*agent.AssistantMessage, error) {
	var h ProviderFailoverHooks
	if len(hooks) > 0 {
		h = hooks[0]
	}
	if !failover.Enabled || len(candidates) == 0 {
		return RunTurnWithAutoRetry(ctx, quick, contextWindow, attempt, func(event AutoRetryEvent) error {
			if emit != nil {
				emit(event)
			}
			return nil
		}, wait, h.Park, h.AuthRecovery)
	}
	total, retriesOnProvider, candidateIndex := uint32(0), uint32(0), 0
	switched := false
	restoreIfSwitched := func() (*string, error) {
		if !switched || restore == nil {
			return nil, nil
		}
		return restore()
	}
	emitEnd := func(aborted, success bool, attempt uint32, final *string, restored *string) {
		if emit != nil {
			emit(AutoRetryEvent{Kind: "end", Aborted: aborted, Success: success, Attempt: attempt, FinalError: final, RestoredModel: restored})
		}
	}
	fail := func(message *agent.AssistantMessage, attemptNo uint32, final string) (*agent.AssistantMessage, error) {
		_, err := restoreIfSwitched()
		if err != nil {
			return nil, err
		}
		text := final
		emitEnd(false, false, attemptNo, &text, nil)
		return message, nil
	}
	abort := func(message *agent.AssistantMessage, attemptNo uint32) (*agent.AssistantMessage, error) {
		_, err := restoreIfSwitched()
		if err != nil {
			return nil, err
		}
		text := "Retry cancelled"
		emitEnd(true, false, attemptNo, &text, nil)
		stopped := WithStopReasonAborted(*message)
		return &stopped, nil
	}
	for {
		message, err := attempt()
		if err != nil {
			return nil, err
		}
		if message == nil {
			return nil, fmt.Errorf("provider failover attempt returned no assistant message")
		}
		if message.StopReason != agent.StopReasonError {
			if switched || total > 0 {
				primary, err := restoreIfSwitched()
				if err != nil {
					return nil, err
				}
				emitEnd(message.StopReason == agent.StopReasonAborted, true, total, nil, primary)
			}
			return message, nil
		}
		if ctx.Err() != nil {
			return abort(message, total)
		}
		kind, status := ProviderStreamFailureKind(message), ProviderStreamFailureStatus(message)
		overflow := IsContextOverflowFailure(message, contextWindow)
		nonRetryable := IsAgentLifecycleFailure(message) || overflow || IsUnsupportedToolFailure(message) || IsPermanentProviderFailureKind(kind, total, status)
		if nonRetryable {
			_, err := restoreIfSwitched()
			if err != nil {
				return nil, err
			}
			if total > 0 || (HasProviderStreamFailure(message) && !overflow) {
				text := providerRetryFinalError(message)
				emitEnd(false, false, total, &text, nil)
			}
			return message, nil
		}
		if rejected := EndTurnOnAuthRejection(message, h.AuthRecovery); rejected != nil {
			text := providerRetryFinalError(rejected)
			return fail(rejected, total, text)
		}
		total++
		retriesOnProvider++
		if total > MaxTotalProviderRetries {
			return fail(message, total-1, providerRetryFinalError(message))
		}
		if retriesOnProvider > failover.MaxRetries {
			if candidateIndex >= len(candidates) {
				return fail(message, total, providerRetryFinalError(message))
			}
			candidate := candidates[candidateIndex]
			candidateIndex++
			retriesOnProvider = 0
			if switchTo != nil {
				if err = switchTo(candidate); err != nil {
					return nil, err
				}
			}
			switched = true
			if emit != nil {
				emit(AutoRetryEvent{Kind: "start", Attempt: total, MaxAttempts: failover.MaxRetries, DelayMS: 0, ErrorMessage: providerRetryFinalError(message), Reason: RetryStartReason{BackupModel: candidate.Provider + "/" + candidate.ID}})
			}
			continue
		}
		retryAfter := ProviderStreamFailureRetryAfterMS(message)
		delay := FailoverRetryDelay(retriesOnProvider, retryAfter, retryAfter > 0, failover, quick.MaxRetryDelayMS)
		if delay.ExceedsCap {
			if _, err := restoreIfSwitched(); err != nil {
				return nil, err
			}
			final := providerWaitCapError(message, retryAfter, quick.MaxRetryDelayMS, h.Park)
			emitEnd(false, false, total-1, &final, nil)
			return message, nil
		}
		ms := JitteredDelayMS(delay.DelayMS, RetryJitterRand01())
		if emit != nil {
			emit(AutoRetryEvent{Kind: "start", Attempt: retriesOnProvider, MaxAttempts: failover.MaxRetries, DelayMS: ms, ErrorMessage: providerRetryFinalError(message), Reason: RetryStartReason{Quick: true}})
		}
		if wait != nil {
			if !wait(ctx, time.Duration(ms)*time.Millisecond) {
				return abort(message, total)
			}
		} else {
			timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return abort(message, total)
			case <-timer.C:
			}
		}
	}
}

func providerWaitCapError(message *agent.AssistantMessage, retryAfterMS, maxRetryDelayMS uint64, park ProviderParkCallback) string {
	abort := fmt.Sprintf("Provider requested a %ds wait before retrying (above retry.provider.maxRetryDelayMs=%dms)", (retryAfterMS+999)/1000, maxRetryDelayMS)
	if park != nil && IsQuotaBlockFailure(message) {
		if outcome := park(message, abort); outcome != nil && outcome.StatusMessage != "" {
			return outcome.StatusMessage
		}
	}
	return fmt.Sprintf("%s: %s", abort, providerRetryFinalError(message))
}
