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
	var previous *SessionSnapshot
	var previousGeneration uint64
	ticker := time.NewTicker(goalWatchdogTick)
	defer ticker.Stop()
	sameSession := func(origin *SessionSnapshot, generation uint64) bool {
		current := w.coreSnapshot()
		return origin != nil && current != nil && w.replacement.Load() == nil && w.replacementGeneration.Load() == generation && current.Generation == origin.Generation && current.storeSlot == origin.storeSlot
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		generation := w.replacementGeneration.Load()
		snapshot := w.coreSnapshot()
		if snapshot == nil || w.replacement.Load() != nil {
			continue
		}
		if previous != nil && (previousGeneration != generation || previous.Generation != snapshot.Generation || previous.storeSlot != snapshot.storeSlot) {
			idleSince, sinceStart, lastError = time.Now(), true, ""
		}
		previous, previousGeneration = snapshot, generation
		admission := engine.captureGoalAdmission()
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
		if !goalWatchdogDue(state) || !sameSession(snapshot, generation) {
			continue
		}
		idleSince, sinceStart = time.Now(), false
		_, err := engine.admitGoalContinuationWith(ctx, core.ContinuationTriggerTurnEnd, core.GoalContinuationBlockers{}, admission)
		if ctx.Err() != nil {
			return
		}
		if !sameSession(snapshot, generation) {
			lastError = ""
			continue
		}
		if err == nil {
			lastError = ""
			continue
		}
		log.Printf("beehive: goal watchdog continuation failed: %v", err)
		if err.Error() == lastError {
			continue
		}
		lastError = err.Error()
		row := map[string]any{"role": "custom", "customType": "goal_continuation_error", "content": "Goal continuation failed: " + lastError, "display": true, "timestamp": time.Now().UnixMilli()}
		loop, release := w.acquireSessionLoop()
		loopErr := loop.Do(context.Background(), func(session *SessionCore) error {
			if session == nil || session.Generation != snapshot.Generation || w.replacement.Load() != nil || w.replacementGeneration.Load() != generation {
				return nil
			}
			if (session.Store == nil) != (snapshot.storeSlot == nil) {
				return nil
			}
			if session.Store != nil && &session.Store.published != snapshot.storeSlot {
				return nil
			}
			w.emitCustomRowLocked(row)
			return nil
		})
		release()
		if loopErr != nil {
			log.Printf("beehive: goal watchdog notice failed: %v", loopErr)
		}
	}
}
