package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
		state := w.coreSnapshot()
		idle := !state.Busy && (state.SteeringCount == 0 && state.FollowUpCount == 0 || state.QueuedInputSuspended || w.inputPauses.Paused())
		changed := state.stateChanged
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

func (w *Worker) handleCompaction(ctx context.Context, payload json.RawMessage, admission compactionAdmission) (response DaemonResponse) {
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
	loop, release := w.acquireSessionLoop()
	defer release()
	state := w.coreSnapshot()
	busy, compacting := state.Busy, state.Compacting
	var expectedStore *SessionFile
	var expectedGeneration string
	if busy && whenBusy == "boundary" {
		engine, ok := w.Engine.(interface{ ScheduleBoundaryCompaction(*string) bool })
		if !ok {
			return responseSuccess(nil, command, map[string]any{"scheduled": false})
		}
		return responseSuccess(nil, command, map[string]any{"scheduled": engine.ScheduleBoundaryCompaction(customInstructions)})
	}
	if admission == compactionExternal {
		var wasSuppressAbortedRow, wasInputSuspended bool
		w.recoveryMu.Lock()
		err := loop.Do(context.Background(), func(session *SessionCore) error {
			if session == nil {
				return errors.New("session core is unavailable")
			}
			expectedStore, expectedGeneration = session.Store, session.Generation
			busy, compacting = session.Busy, session.Compacting
			wasSuppressAbortedRow, wasInputSuspended = session.SuppressAbortedRow, session.QueuedInputSuspended
			if journal := w.recoveryJournal; journal != nil {
				var sessionID string
				var sessionFile *string
				if session.Store != nil {
					sessionID, sessionFile = session.Store.Header.ID, &session.Store.Path
				}
				if err := journal.RecordQueueState(session.ActiveSessionID, sessionID, sessionFile, session.Busy || len(session.steeringItems()) != 0 || len(session.followUpItems()) != 0, "queue_suspended", true); err != nil {
					return err
				}
			}
			session.QueuedInputSuspended = true
			if busy {
				session.AbortRequested, session.TurnCancelled, session.SuppressAbortedRow = true, true, true
			}
			return nil
		})
		w.recoveryMu.Unlock()
		if err != nil {
			return responseFailure(nil, command, "Could not persist queue suspension state", nil)
		}
		defer func() {
			if err := loop.Do(context.Background(), func(session *SessionCore) error {
				if session != nil && session.Store == expectedStore && session.Generation == expectedGeneration {
					session.SuppressAbortedRow = wasSuppressAbortedRow
					close(w.stateChanged)
					w.stateChanged = make(chan struct{})
				}
				return nil
			}); err != nil {
				response = responseFailure(nil, command, fmt.Sprintf("Could not restore compaction state: %v", err), nil)
			}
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
	if err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return errors.New("session core is unavailable")
		}
		if admission == compactionExternal {
			if session.Store != expectedStore || session.Generation != expectedGeneration {
				return errors.New("Session changed before compaction")
			}
		} else {
			expectedStore, expectedGeneration = session.Store, session.Generation
		}
		session.Compacting = true
		close(w.stateChanged)
		w.stateChanged = make(chan struct{})
		return nil
	}); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	ownsCompactionState := true
	clearCompactionState := func() error {
		if !ownsCompactionState {
			return nil
		}
		err := loop.Do(context.Background(), func(session *SessionCore) error {
			if session != nil && session.Store == expectedStore && session.Generation == expectedGeneration {
				session.Compacting = false
				close(w.stateChanged)
				w.stateChanged = make(chan struct{})
			}
			return nil
		})
		if err == nil {
			ownsCompactionState = false
		}
		return err
	}
	defer func() {
		if err := clearCompactionState(); err != nil {
			response = responseFailure(nil, command, err.Error(), nil)
		}
	}()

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
	if err := clearCompactionState(); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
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
			state := w.coreSnapshot()
			hasQueued := state.SteeringCount != 0 || state.FollowUpCount != 0
			if !hasQueued {
				continuation, mintErr := engine.MintPostCompactionGoalContinuation(ctx)
				if mintErr != nil {
					w.emitEngineWorkerEvent(map[string]any{"type": "goal_continuation_failed", "error": mintErr.Error()})
				}
				if continuation != nil {
					work := GoalTurnEndWork{Request: continuation.Request, PendingHandle: continuation.PendingHandle, Rollback: continuation.Rollback, DeferRollback: continuation.DeferRollback}
					if len(continuation.GoalUpdate) != 0 {
						update := continuation.GoalUpdate
						work.GoalUpdate = &update
					}
					err := w.AdmitGoalFollowUp(work)
					if err != nil && continuation.Rollback != nil {
						err = errors.Join(err, continuation.Rollback())
					}
					engine.ReleaseGoalContinuationHandle(continuation.PendingHandle)
					if err != nil {
						return responseFailure(nil, command, "Could not admit post-compaction goal: "+err.Error(), nil)
					}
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
