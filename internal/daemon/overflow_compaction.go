package daemon

import (
	"sync"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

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

// OverflowGuards reports whether assistant is a recoverable overflow from the
// currently routed model and after the latest compaction boundary. A pending
// scheduled compaction enables recovery even when automatic compaction is off.
func OverflowGuards(assistant *agent.AssistantMessage, runModel types.Model, latestCompactionTimestamp *uint64, compactionEnabled, compactionScheduled bool) bool {
	if assistant == nil || (!compactionEnabled && !compactionScheduled) {
		return false
	}
	if assistant.Provider != runModel.Provider || assistant.Model != runModel.ID {
		return false
	}
	if latestCompactionTimestamp != nil && assistant.Timestamp >= 0 && uint64(assistant.Timestamp) <= *latestCompactionTimestamp {
		return false
	}
	return core.IsContextOverflowFailure(assistant, runModel.ContextWindow)
}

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
