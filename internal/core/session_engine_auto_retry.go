package core

import (
	"context"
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
type AuthRecoveryFuture func() <-chan AuthRecovery
type AuthRecoveryCallback func(*agent.AssistantMessage) AuthRecoveryFuture

// RunTurnWithAutoRetry drives interactive retries while leaving provider execution and event delivery to callbacks.
func RunTurnWithAutoRetry(ctx context.Context, policy ProviderRetryPolicy, attempt func() (*agent.AssistantMessage, error), wait func(context.Context, time.Duration) bool, emit func(AutoRetryEvent)) (*agent.AssistantMessage, error) {
	max := policy.MaxRetries
	if !policy.Enabled {
		max = 0
	}
	retries := uint32(0)
	for {
		m, err := attempt()
		if err != nil {
			return nil, err
		}
		if m == nil {
			return nil, nil
		}
		if m.StopReason != agent.StopReasonError {
			if retries > 0 && emit != nil {
				emit(AutoRetryEvent{Kind: "end", Attempt: retries, Success: true})
			}
			return m, nil
		}
		if ctx.Err() != nil {
			a := WithStopReasonAborted(*m)
			return &a, nil
		}
		if retries >= max || IsAgentLifecycleFailure(m) || IsUnsupportedToolFailure(m) || IsPermanentProviderFailureKind(ProviderStreamFailureKind(m), retries, ProviderStreamFailureStatus(m)) {
			if retries > 0 && emit != nil {
				msg := messageError(m)
				emit(AutoRetryEvent{Kind: "end", Attempt: retries, Success: false, FinalError: &msg})
			}
			return m, nil
		}
		delay := ProviderRetryDelayFor(retries+1, ProviderStreamFailureRetryAfterMS(m), ProviderStreamFailureRetryAfterMS(m) > 0, policy)
		if delay.ExceedsCap {
			return m, nil
		}
		delayMS := JitteredDelayMS(delay.DelayMS, RetryJitterRand01())
		if emit != nil {
			emit(AutoRetryEvent{Kind: "start", Attempt: retries + 1, MaxAttempts: max, DelayMS: delayMS, ErrorMessage: messageError(m), Reason: RetryStartReason{Quick: true}})
		}
		if wait == nil {
			timer := time.NewTimer(time.Duration(delayMS) * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				a := WithStopReasonAborted(*m)
				return &a, nil
			case <-timer.C:
			}
		} else if !wait(ctx, time.Duration(delayMS)*time.Millisecond) {
			a := WithStopReasonAborted(*m)
			return &a, nil
		}
		retries++
	}
}
func messageError(m *agent.AssistantMessage) string {
	if m.ErrorMessage != nil && *m.ErrorMessage != "" {
		return *m.ErrorMessage
	}
	return "Request failed"
}
