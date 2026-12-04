package daemon

import (
	"context"
	"time"
)

const (
	reapTermGrace        = 2 * time.Second
	reapKillVerify       = time.Second
	reapStopForceTimeout = 10 * time.Second
	reapPollInterval     = 25 * time.Millisecond
)

type ReapKind uint8

const (
	ReapWorker ReapKind = iota
	ReapSupervisor
)

type ReapOutcome uint8

const (
	ReapAlreadyGone ReapOutcome = iota
	ReapTerm
	ReapKill
	ReapSurvived
)

// ReapTarget binds process signaling to the identity observed during discovery.
type ReapTarget struct {
	PID          uint32
	StartID      string
	WorkerSocket string
	Kind         ReapKind
}

// ReapProcess escalates TERM to KILL only while the target identity remains current.
// Probe must return false when the observed process is gone; signal returns whether delivery succeeded.
func ReapProcess(ctx context.Context, target ReapTarget, identityCurrent func(ReapTarget) bool, probe func(uint32) bool, signal func(uint32, bool) bool, termGrace, killVerify time.Duration) ReapOutcome {
	if !identityCurrent(target) || !probe(target.PID) {
		return ReapAlreadyGone
	}
	send := func(kill bool) bool {
		if !identityCurrent(target) || !probe(target.PID) {
			return false
		}
		return signal(target.PID, kill)
	}
	if !send(false) {
		return ReapSurvived
	}
	if waitGone(ctx, target, identityCurrent, probe, termGrace) {
		return ReapTerm
	}
	if send(true) && waitGone(ctx, target, identityCurrent, probe, killVerify) {
		return ReapKill
	}
	return ReapSurvived
}

func waitGone(ctx context.Context, target ReapTarget, identityCurrent func(ReapTarget) bool, probe func(uint32) bool, budget time.Duration) bool {
	timer := time.NewTimer(budget)
	defer timer.Stop()
	ticker := time.NewTicker(reapPollInterval)
	defer ticker.Stop()
	for {
		if !identityCurrent(target) || !probe(target.PID) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return false
		case <-ticker.C:
		}
	}
}

// StopProcess uses the CLI stop's longer force-verification budget.
func StopProcess(ctx context.Context, target ReapTarget, identityCurrent func(ReapTarget) bool, probe func(uint32) bool, signal func(uint32, bool) bool) ReapOutcome {
	return ReapProcess(ctx, target, identityCurrent, probe, signal, reapTermGrace, reapStopForceTimeout)
}
