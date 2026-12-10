package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"sync"
	"sync/atomic"
	"time"
)

func (w *Worker) HandleAbortBash() DaemonResponse {
	const command = "abort_bash"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	if w.userBash != nil {
		w.userBash.Abort()
	}
	return responseSuccess(nil, command, nil)
}

func (w *Worker) requireCreated(command string) error {
	if w == nil {
		return errors.New("Session is still initializing")
	}
	core := w.coreSnapshot()
	if !core.Created {
		return errors.New("Session is still initializing")
	}
	if core.ShutdownRequested {
		return errors.New("Session is shutting down")
	}
	return nil
}

// IdleGate broadcasts state transitions to waiters. A waiter can cancel without
// leaving a goroutine behind; SetIdle(true) releases every registered waiter.
type IdleGate struct {
	mu   sync.Mutex
	cond *sync.Cond
	idle bool
}

func NewIdleGate() *IdleGate { gate := &IdleGate{}; gate.cond = sync.NewCond(&gate.mu); return gate }
func (g *IdleGate) SetIdle(idle bool) {
	g.mu.Lock()
	g.idle = idle
	if idle {
		g.cond.Broadcast()
	}
	g.mu.Unlock()
}
func (g *IdleGate) Wait(ctx context.Context) bool {
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			g.mu.Lock()
			g.cond.Broadcast()
			g.mu.Unlock()
		case <-done:
		}
	}()
	defer close(done)
	g.mu.Lock()
	defer g.mu.Unlock()
	for !g.idle && ctx.Err() == nil {
		g.cond.Wait()
	}
	return ctx.Err() == nil
}

// SessionWorkState captures the flags that gate runtime retirement.
type SessionWorkState struct{ Busy, Compacting bool }

func (s SessionWorkState) Settled() bool { return !s.Busy && !s.Compacting }
func (s SessionWorkState) Idle(steering, followUps int, inputPaused bool) bool {
	return !s.Busy && ((steering == 0 && followUps == 0) || inputPaused)
}

// SessionWorkGate parks until both turn and compaction work have settled.
type SessionWorkGate struct {
	mu      sync.Mutex
	state   SessionWorkState
	changed chan struct{}
}

func NewSessionWorkGate() *SessionWorkGate { return &SessionWorkGate{changed: make(chan struct{})} }
func (g *SessionWorkGate) Set(state SessionWorkState) {
	g.mu.Lock()
	g.state = state
	close(g.changed)
	g.changed = make(chan struct{})
	g.mu.Unlock()
}
func (g *SessionWorkGate) WaitSettled(ctx context.Context) bool {
	for {
		g.mu.Lock()
		if g.state.Settled() {
			g.mu.Unlock()
			return true
		}
		changed := g.changed
		g.mu.Unlock()
		select {
		case <-ctx.Done():
			return false
		case <-changed:
		}
	}
}

// activeLifecycle classifies session visibility from runtime identity, transcript state, and activity.
func activeLifecycle(runtimeKind string, messageless, busy bool) string {
	if runtimeKind == "subagent" || !messageless || busy {
		return "live"
	}
	return "draft"
}

// WaitForIdle waits until no turn is active and the input lanes are empty or parked.
func (w *Worker) WaitForIdle(ctx context.Context) error {
	if w == nil || w.Core == nil {
		return nil
	}
	for {
		w.lockCore()
		core := w.Core
		idle := !core.Busy && (len(core.steeringItems()) == 0 && len(core.followUpItems()) == 0 || core.QueuedInputSuspended || w.inputPauses.Paused())
		changed := w.stateChanged
		w.unlockCore()
		if idle {
			return nil
		}
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-changed:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// WaitUntilQuiescent extends worker idleness to tracked descendant work when
// the engine exposes a child-settlement observer. It rechecks idleness after
// child settlement because settling a child may enqueue terminal notices.
func (w *Worker) WaitUntilQuiescent(ctx context.Context, waitForChildren bool) error {
	for {
		if err := w.WaitForIdle(ctx); err != nil {
			return err
		}
		if !waitForChildren {
			return nil
		}
		children, ok := w.Engine.(interface {
			WaitForChildSettle(context.Context) error
			HasRunningSubagents() bool
		})
		if !ok {
			return errors.New("child quiescence is unavailable")
		}
		if err := children.WaitForChildSettle(ctx); err != nil {
			return err
		}
		if err := w.WaitForIdle(ctx); err != nil {
			return err
		}
		if !children.HasRunningSubagents() {
			return nil
		}
	}
}

// HandleWaitForIdle waits for active and queued worker input to settle.
func (w *Worker) HandleWaitForIdle(ctx context.Context) DaemonResponse {
	if err := w.WaitUntilQuiescent(ctx, false); err != nil {
		return responseFailure(nil, "wait_for_idle", err.Error(), nil)
	}
	return responseSuccess(nil, "wait_for_idle", nil)
}

// HandleCompaction runs one explicit compaction and preserves the wire result
// shape used by the worker command protocol.
func (w *Worker) HandleCompaction(ctx context.Context, payload json.RawMessage) DaemonResponse {
	return w.handleCompaction(ctx, payload, compactionExternal)
}

type compactionAdmission uint8

const (
	compactionExternal compactionAdmission = iota
	compactionQueued
)

func (w *Worker) handleCompaction(ctx context.Context, payload json.RawMessage, admission compactionAdmission) DaemonResponse {
	const command = "compact"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var requestFields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &requestFields); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var customInstructions *string
	if raw, ok := requestFields["customInstructions"]; ok {
		var value string
		if json.Unmarshal(raw, &value) == nil {
			customInstructions = &value
		}
	}
	var whenBusy string
	if raw, ok := requestFields["whenBusy"]; ok {
		_ = json.Unmarshal(raw, &whenBusy)
	}
	w.lockCore()
	busy, compacting := w.Core.Busy, w.Core.Compacting
	w.unlockCore()
	if busy && whenBusy == "boundary" {
		engine, ok := w.Engine.(interface{ ScheduleBoundaryCompaction(*string) bool })
		if !ok {
			return responseSuccess(nil, command, map[string]any{"scheduled": false})
		}
		return responseSuccess(nil, command, map[string]any{"scheduled": engine.ScheduleBoundaryCompaction(customInstructions)})
	}
	if admission == compactionExternal {
		w.recoveryMu.Lock()
		w.lockCore()
		wasSuppressAbortedRow := w.Core.SuppressAbortedRow
		wasInputSuspended := w.Core.QueuedInputSuspended
		if journal := w.recoveryJournal; journal != nil {
			lanes := queueLanes(w.Core)
			var sessionID string
			var sessionFile *string
			if w.Core.Store != nil {
				sessionID, sessionFile = w.Core.Store.Header.ID, &w.Core.Store.Path
			}
			if err := journal.RecordQueueCheckpoint(w.Core.ActiveSessionID, sessionID, sessionFile, w.Core.Busy || len(lanes.Steering) != 0 || len(lanes.FollowUp) != 0, "queue_suspended", lanes.Steering, lanes.FollowUp, true); err != nil {
				w.unlockCore()
				w.recoveryMu.Unlock()
				return responseFailure(nil, command, "Could not persist queue suspension state", nil)
			}
		}
		w.Core.QueuedInputSuspended = true
		if busy {
			w.Core.AbortRequested = true
			w.Core.TurnCancelled = true
			w.Core.SuppressAbortedRow = true
		}
		w.unlockCore()
		w.recoveryMu.Unlock()
		defer func() {
			w.lockCore()
			w.Core.SuppressAbortedRow = wasSuppressAbortedRow
			w.unlockCore()
			w.signalStateChanged()
		}()
		if busy || compacting {
			if engine, ok := w.Engine.(interface{ AbortCompaction() bool }); ok {
				engine.AbortCompaction()
			}
			if busy && w.Engine != nil {
				w.Engine.AbortInFlightTurn()
			}
			if err := w.WaitForIdle(ctx); err != nil {
				return responseFailure(nil, command, err.Error(), nil)
			}
			if compacting {
				if err := w.WaitForSettled(ctx); err != nil {
					return responseFailure(nil, command, err.Error(), nil)
				}
			}
		}
		if !wasInputSuspended {
			defer w.resumeQueuedInput()
		}
	}
	w.lockCore()
	w.Core.Compacting = true
	close(w.stateChanged)
	w.stateChanged = make(chan struct{})
	w.unlockCore()
	ownsCompactionState := true
	clearCompactionState := func() {
		if !ownsCompactionState {
			return
		}
		w.lockCore()
		w.Core.Compacting = false
		close(w.stateChanged)
		w.stateChanged = make(chan struct{})
		w.unlockCore()
		ownsCompactionState = false
	}
	defer clearCompactionState()
	eventSink := newWorkerTurnEventSink(w, nil, LaneSteering)
	defer eventSink.coalescer.Close()
	emitEvent := func(kind string, payload any) bool {
		event, err := EngineEventValue(kind, payload)
		if err != nil {
			log.Printf("beehive: encode compaction event: %v", err)
			return false
		}
		return eventSink.Emit(event)
	}
	emitEnd := func(outcome CompactionOutcome) {
		end, err := CompactionEndEvent(outcome, customInstructions)
		if err != nil {
			message, severity := err.Error(), "error"
			end = CompactionEndUnsuccessful("manual", false, &message, &severity, customInstructions)
		}
		if !emitEvent("compaction_end", end) {
			log.Print("beehive: emit manual compaction end event failed")
		}
	}
	if !emitEvent("compaction_start", CompactionStartEvent("manual", customInstructions)) {
		log.Print("beehive: emit manual compaction start event failed")
	}
	outcome, err := w.Engine.RunCompaction(ctx, CompactionRequest{CustomInstructions: customInstructions})
	if err != nil {
		emitEnd(CompactionOutcome{Kind: "failed", Error: err.Error()})
		return responseFailure(nil, command, err.Error(), nil)
	}
	if outcome.Kind == "compacted" {
		if outcome.Run == nil {
			message := "Compaction completed without a result"
			emitEnd(CompactionOutcome{Kind: "failed", Error: message})
			return responseFailure(nil, command, message, nil)
		}
		var entryValue any
		if json.Valid(outcome.Run.Entry) {
			entryValue = json.RawMessage(outcome.Run.Entry)
		}
		compaction := map[string]any{
			"entry":  entryValue,
			"result": json.RawMessage(outcome.Run.Result),
		}
		if len(outcome.Run.Usage) > 0 && json.Valid(outcome.Run.Usage) {
			compaction["usage"] = json.RawMessage(outcome.Run.Usage)
		}
		if customInstructions != nil {
			compaction["customInstructions"] = *customInstructions
		}
		if !emitEvent("compaction", compaction) {
			log.Print("beehive: emit manual compaction entry failed")
		}
		if len(outcome.Run.IpythonState) > 0 && !emitEvent("custom_message", map[string]any{"message": outcome.Run.IpythonState}) {
			log.Print("beehive: emit post-compaction IPython state failed")
		}
		if !emitEvent("compaction_end", CompactionEndSuccess("manual", outcome.Run.Result, false, customInstructions)) {
			log.Print("beehive: emit manual compaction end event failed")
		}
	} else {
		emitEnd(outcome)
	}
	clearCompactionState()
	w.PushRosterDelta()
	select {
	case w.Work <- struct{}{}:
	default:
	}
	goalContinueScheduled := false
	if outcome.Kind == "compacted" && outcome.Run != nil {
		if engine, ok := w.Engine.(interface {
			GoalStateValue() any
			MintPostCompactionGoalContinuation(context.Context) (*GoalContinuation, error)
			ReleaseGoalContinuationHandle(*atomic.Bool)
		}); ok && isActiveGoal(engine.GoalStateValue()) {
			w.lockCore()
			hasQueued := len(w.Core.steeringItems()) != 0 || len(w.Core.followUpItems()) != 0
			w.unlockCore()
			if !hasQueued {
				continuation, mintErr := engine.MintPostCompactionGoalContinuation(ctx)
				if mintErr != nil {
					w.emitEngineWorkerEvent(map[string]any{"type": "goal_continuation_failed", "error": mintErr.Error()})
				}
				if continuation != nil {
					if len(continuation.GoalUpdate) != 0 {
						var goal any
						if json.Unmarshal(continuation.GoalUpdate, &goal) == nil {
							w.lockCore()
							w.Core.PersistGoalState(goal)
							w.unlockCore()
							w.emitEngineWorkerEvent(map[string]any{"type": "goal_update", "goal": goal})
						}
					}
					images := make([]PromptImage, 0, len(continuation.Request.Images))
					for _, raw := range continuation.Request.Images {
						var image PromptImage
						if json.Unmarshal(raw, &image) == nil {
							images = append(images, image)
						}
					}
					w.lockCore()
					w.Core.Enqueue(LaneFollowUp, QueuedItem{Priority: PriorityBackground, Message: continuation.Request.Message, CustomMessage: continuation.Request.CustomMessage, Policy: TurnInjected, Images: images})
					w.unlockCore()
					w.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: "follow_up_queued"})
					engine.ReleaseGoalContinuationHandle(continuation.PendingHandle)
				}
			}
			goalContinueScheduled = true
		}
	}
	if outcome.Kind == "compacted" && !goalContinueScheduled {
		if engine, ok := w.Engine.(*AgentSessionEngine); ok {
			result, refineErr := engine.consumeCompactAutoRefineRound(ctx)
			if refineErr != nil {
				w.emitEngineWorkerEvent(map[string]any{"type": "refine_failed", "error": refineErr.Error()})
			} else if result != nil {
				w.emitEngineWorkerEvent(map[string]any{"type": "refine_complete", "result": *result})
			}
		}
	}
	switch outcome.Kind {
	case "compacted":
		if outcome.Run == nil {
			return responseFailure(nil, command, "Compaction completed without a result", nil)
		}
		result, err := CompactionResultValue(outcome.Run.Result, outcome.Run.Entry)
		if err != nil {
			return responseFailure(nil, command, err.Error(), nil)
		}
		return responseSuccess(nil, command, result)
	case "skipped":
		return responseFailure(nil, command, outcome.Message, nil)
	case "aborted":
		return responseFailure(nil, command, "Compaction cancelled", nil)
	case "cancelled":
		return responseFailure(nil, command, "Compaction cancelled", nil)
	case "failed":
		return responseFailure(nil, command, outcome.Error, nil)
	default:
		return responseFailure(nil, command, "Unknown compaction outcome: "+outcome.Kind, nil)
	}
}
