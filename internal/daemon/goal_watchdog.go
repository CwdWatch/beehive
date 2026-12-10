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
// been idle long enough, more slowly while a subagent is still mid-turn. The first check after the
// worker starts ignores busy subagents: a restart may have stopped some of them, and the session
// has to look.
var (
	goalWatchdogTick      = 15 * time.Second
	goalIdleRetryAfter    = 30 * time.Second
	goalChildBusyInterval = 5 * time.Minute
)

type goalWatchdogState struct {
	goalActive, busy, queued, childBusy, sinceStart bool
	idleFor                                         time.Duration
}

func goalWatchdogDue(s goalWatchdogState) bool {
	if !s.goalActive || s.busy || s.queued {
		return false
	}
	if s.childBusy && !s.sinceStart {
		return s.idleFor >= goalChildBusyInterval
	}
	return s.idleFor >= goalIdleRetryAfter
}

func (w *Worker) runGoalWatchdog(ctx context.Context, engine *AgentSessionEngine) {
	idleSince := time.Now()
	sinceStart := true
	lastError := ""
	ticker := time.NewTicker(goalWatchdogTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		snapshot := w.coreSnapshot()
		busy := snapshot.Busy || snapshot.Compacting
		queued := snapshot.QueuedInputSuspended || snapshot.SteeringCount != 0 || snapshot.FollowUpCount != 0
		if busy || queued {
			idleSince, sinceStart = time.Now(), false
			continue
		}
		goal := engine.CurrentGoalState()
		state := goalWatchdogState{goalActive: goal != nil && goal.Status == types.GoalStatusActive, idleFor: time.Since(idleSince), sinceStart: sinceStart}
		if state.goalActive {
			state.childBusy = engine.children != nil && engine.children.AnyChildBusy()
		}
		if !goalWatchdogDue(state) {
			continue
		}
		idleSince, sinceStart = time.Now(), false
		if _, err := engine.admitGoalContinuation(ctx, core.ContinuationTriggerTurnEnd, core.GoalContinuationBlockers{}); err != nil {
			log.Printf("beehive: goal watchdog continuation failed: %v", err)
			if err.Error() != lastError {
				lastError = err.Error()
				w.emitCustomRow(map[string]any{"role": "custom", "customType": "goal_continuation_error", "content": "Goal continuation failed: " + lastError, "display": true, "timestamp": time.Now().UnixMilli()})
			}
		} else {
			lastError = ""
		}
	}
}
