package daemon

import (
	"context"
	"log"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// An idle session with an active goal must not sit idle: after a restart nothing else wakes it,
// and a missed retry leaves the goal stuck. The watchdog re-consults the goal once the session has
// been idle long enough, more slowly while a subagent is still mid-turn.
var (
	goalWatchdogTick      = 15 * time.Second
	goalIdleRetryAfter    = 30 * time.Second
	goalChildBusyInterval = 5 * time.Minute
)

type goalWatchdogState struct {
	goalActive, busy, queued, childBusy bool
	idleFor                             time.Duration
}

func goalWatchdogDue(s goalWatchdogState) bool {
	if !s.goalActive || s.busy || s.queued {
		return false
	}
	if s.childBusy {
		return s.idleFor >= goalChildBusyInterval
	}
	return s.idleFor >= goalIdleRetryAfter
}

func (w *Worker) runGoalWatchdog(ctx context.Context, engine *AgentSessionEngine) {
	idleSince := time.Now()
	ticker := time.NewTicker(goalWatchdogTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		w.Mu.Lock()
		busy := w.Core.Busy || w.Core.Compacting
		queued := w.Core.QueuedInputSuspended || len(w.Core.Steering) != 0 || len(w.Core.FollowUp) != 0
		w.Mu.Unlock()
		if busy || queued {
			idleSince = time.Now()
			continue
		}
		goal := engine.CurrentGoalState()
		state := goalWatchdogState{goalActive: goal != nil && goal.Status == types.GoalStatusActive, idleFor: time.Since(idleSince)}
		if state.goalActive {
			state.childBusy = engine.children != nil && engine.children.AnyChildBusy()
		}
		if !goalWatchdogDue(state) {
			continue
		}
		idleSince = time.Now()
		if _, err := engine.admitGoalContinuation(ctx, core.ContinuationTriggerTurnEnd, core.GoalContinuationBlockers{}); err != nil {
			log.Printf("beehive: goal watchdog continuation failed: %v", err)
		}
	}
}
