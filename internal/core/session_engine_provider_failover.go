package core

import (
	"context"
	agent "github.com/csmoke66/beehive/internal/agent"
	"time"
)

type ProviderFailoverPolicy struct {
	Enabled     bool
	MaxRetries  uint32
	BaseDelayMS uint64
	MaxDelayMS  uint64
}

var DefaultProviderFailoverPolicy = ProviderFailoverPolicy{Enabled: true, MaxRetries: 3, BaseDelayMS: 1000, MaxDelayMS: 30000}

const MaxTotalProviderRetries uint32 = 8

// FailoverRetryDelay applies the per-provider failover schedule and Retry-After cap.
func FailoverRetryDelay(attempt uint32, retryAfterMS uint64, hasRetryAfter bool, p ProviderFailoverPolicy, serverWaitCapMS uint64) ProviderRetryDelay {
	return ProviderRetryDelayFor(attempt, retryAfterMS, hasRetryAfter, ProviderRetryPolicy{Enabled: true, MaxRetries: p.MaxRetries, BaseDelayMS: p.BaseDelayMS, MaxRetryDelayMS: serverWaitCapMS, MaxDelayMS: p.MaxDelayMS})
}

// RunTurnWithProviderFailover retries each candidate in order and restores the primary on settlement.
func RunTurnWithProviderFailover(ctx context.Context, quick ProviderRetryPolicy, failover ProviderFailoverPolicy, candidates []agent.Model, contextWindow uint64, attempt func() (*agent.AssistantMessage, error), emit func(AutoRetryEvent), wait func(context.Context, time.Duration) bool, switchTo func(agent.Model) error, restore func() (*string, error)) (*agent.AssistantMessage, error) {
	if !failover.Enabled || len(candidates) == 0 {
		return RunTurnWithAutoRetry(ctx, quick, attempt, wait, emit)
	}
	provider, retries, total := 0, uint32(0), uint32(0)
	switched := false
	finish := func(msg *agent.AssistantMessage, err string, success bool) (*agent.AssistantMessage, error) {
		var primary *string
		var e error
		if switched && restore != nil {
			primary, e = restore()
			if e != nil {
				return nil, e
			}
		}
		if emit != nil && total > 0 {
			ev := AutoRetryEvent{Kind: "end", Attempt: total, Success: success, RestoredModel: primary}
			if err != "" {
				ev.FinalError = &err
			}
			emit(ev)
		}
		return msg, nil
	}
	for {
		m, e := attempt()
		if e != nil {
			return nil, e
		}
		if m == nil {
			return finish(nil, "", true)
		}
		if m.StopReason != agent.StopReasonError {
			return finish(m, "", true)
		}
		if ctx.Err() != nil {
			a := WithStopReasonAborted(*m)
			return finish(&a, "Retry cancelled", false)
		}
		kind, status := ProviderStreamFailureKind(m), ProviderStreamFailureStatus(m)
		if IsAgentLifecycleFailure(m) || IsUnsupportedToolFailure(m) || IsPermanentProviderFailureKind(kind, retries, status) {
			return finish(m, messageError(m), false)
		}
		if retries >= failover.MaxRetries {
			if provider >= len(candidates) || total >= MaxTotalProviderRetries {
				return finish(m, messageError(m), false)
			}
			if switchTo != nil {
				if e = switchTo(candidates[provider]); e != nil {
					return nil, e
				}
			}
			provider++
			switched = true
			retries = 0
			continue
		}
		delay := FailoverRetryDelay(retries+1, ProviderStreamFailureRetryAfterMS(m), ProviderStreamFailureRetryAfterMS(m) > 0, failover, quick.MaxRetryDelayMS)
		if delay.ExceedsCap {
			return finish(m, messageError(m), false)
		}
		ms := JitteredDelayMS(delay.DelayMS, RetryJitterRand01())
		if emit != nil {
			emit(AutoRetryEvent{Kind: "start", Attempt: total + 1, MaxAttempts: MaxTotalProviderRetries, DelayMS: ms, ErrorMessage: messageError(m), Reason: RetryStartReason{BackupModel: candidates[provider].Provider + "/" + candidates[provider].ID}})
		}
		if wait == nil {
			timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				a := WithStopReasonAborted(*m)
				return finish(&a, "Retry cancelled", false)
			case <-timer.C:
			}
		} else if !wait(ctx, time.Duration(ms)*time.Millisecond) {
			a := WithStopReasonAborted(*m)
			return finish(&a, "Retry cancelled", false)
		}
		retries++
		total++
	}
}
