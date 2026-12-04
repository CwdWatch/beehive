package daemon

import "sync"

const OverflowRecoveryFailedMessage = "Context overflow recovery failed after one compact-and-retry attempt. Try reducing context or switching to a larger-context model."

type OverflowRecoveryState uint8

const (
	OverflowIdle OverflowRecoveryState = iota
	OverflowAttempted
	OverflowReported
)

type OverflowArmRun uint8

const (
	OverflowNotApplicable OverflowArmRun = iota
	OverflowRetryTurn
	OverflowFinished
	OverflowCancelled
)

// OverflowRecoveryGuard enforces one compaction retry per overflowing turn.
type OverflowRecoveryGuard struct {
	mu    sync.Mutex
	state OverflowRecoveryState
}

// Reset starts a fresh recovery episode after a new prompt or settled success.
func (g *OverflowRecoveryGuard) Reset() { g.mu.Lock(); g.state = OverflowIdle; g.mu.Unlock() }

// Begin claims the single retry, or reports that an attempt was already spent.
func (g *OverflowRecoveryGuard) Begin(isOverflow bool) OverflowArmRun {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !isOverflow {
		return OverflowNotApplicable
	}
	if g.state != OverflowIdle {
		g.state = OverflowReported
		return OverflowFinished
	}
	g.state = OverflowAttempted
	return OverflowRetryTurn
}

// Finish marks an unsuccessful recovery as reported, deduplicating later notices.
func (g *OverflowRecoveryGuard) Finish() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.state == OverflowReported {
		return false
	}
	g.state = OverflowReported
	return true
}

// State returns the current recovery state.
func (g *OverflowRecoveryGuard) State() OverflowRecoveryState {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.state
}
