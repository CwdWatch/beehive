package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// WaitForSettled parks until both a turn and compaction have ended.
func (w *Worker) WaitForSettled(ctx context.Context) error {
	if w == nil {
		return errors.New("worker is unavailable")
	}
	for {
		w.settledMu.Lock()
		if w.settledChanged == nil {
			w.settledChanged = make(chan struct{})
		}
		changed := w.settledChanged
		snapshot := w.coreSnapshot()
		w.settledMu.Unlock()
		if !snapshot.Busy && !snapshot.Compacting {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

// TeardownForReplacement clears queued work, aborts and settles active work,
// retires the runtime, then closes its children in that order.
func (w *Worker) TeardownForReplacement(ctx context.Context) error {
	if w == nil {
		return errors.New("worker is unavailable")
	}
	pause := w.inputPauses.HoldQueuedWorkPause("session_replacement")
	defer w.releaseQueuedWorkPause(pause)
	loop, releaseLoop := w.acquireSessionLoop()
	defer releaseLoop()
	w.recoveryMu.Lock()
	var ids []string
	if err := loop.Do(context.Background(), func(core *SessionCore) error {
		if core == nil {
			return errors.New("worker is unavailable")
		}
		for _, lane := range [][]QueuedItem{core.steeringItems(), core.followUpItems()} {
			for _, item := range lane {
				if item.InputID != "" {
					ids = append(ids, item.InputID)
				}
			}
		}
		return nil
	}); err != nil {
		w.recoveryMu.Unlock()
		return err
	}
	if w.mailbox != nil {
		if err := w.mailbox.WithdrawMany(ids); err != nil {
			w.recoveryMu.Unlock()
			return err
		}
	}
	if err := loop.Do(context.Background(), func(core *SessionCore) error {
		core.setQueues(nil, nil)
		core.AbortRequested, core.TurnCancelled = true, true
		close(w.stateChanged)
		w.stateChanged = make(chan struct{})
		return nil
	}); err != nil {
		w.recoveryMu.Unlock()
		return err
	}
	w.recoveryMu.Unlock()
	if engine, ok := w.Engine.(interface{ MarkSessionClosed() }); ok {
		engine.MarkSessionClosed()
	}
	if engine, ok := w.Engine.(interface{ UnbindScheduledJobs() }); ok {
		engine.UnbindScheduledJobs()
	}
	if engine, ok := w.Engine.(interface{ AbortCompaction() bool }); ok {
		engine.AbortCompaction()
	}
	w.Engine.AbortInFlightTurn()
	if bash := w.coreSnapshot().userBash; bash != nil && !bash.AbortAndSettle(ctx) {
		return fmt.Errorf("settle user bash during session replacement: %w", ctx.Err())
	}
	if err := w.WaitForSettled(ctx); err != nil {
		return err
	}
	if engine, ok := w.Engine.(*AgentSessionEngine); ok {
		if gate := engine.goalContinuation; gate != nil {
			gate.mu.Lock()
			held := gate.held
			gate.held = nil
			gate.mu.Unlock()
			if held != nil {
				if held.work.DeferRollback != nil {
					held.work.DeferRollback()
				} else {
					ReleaseGoalContinuationHandle(held.work.PendingHandle)
				}
			}
		}
		if handles := engine.BuiltHandles(); handles != nil && handles.Session != nil {
			if err := handles.Session.FlushDeferredGoalRollbacks(); err != nil {
				return fmt.Errorf("flush rejected goal continuations: %w", err)
			}
		}
	}
	engine, ok := w.Engine.(interface{ TeardownForReplacement(context.Context) error })
	if !ok {
		return errors.New("session engine does not support replacement teardown")
	}
	if err := engine.TeardownForReplacement(ctx); err != nil {
		return err
	}
	children, ok := w.Engine.(interface{ CloseRlmChildren(string) error })
	if !ok {
		return errors.New("session engine does not support child close")
	}
	return children.CloseRlmChildren(string(ChildCloseReplaced))
}

func (w *Worker) releaseQueuedWorkPause(pause *QueuedWorkPause) {
	pause.Close()
	select {
	case w.Work <- struct{}{}:
	default:
	}
}

// RebindReplacement refreshes child identity only after runtime state is rebound.
func (w *Worker) RebindReplacement(ctx context.Context) error {
	return w.RefreshReplacedSessionState(ctx)
}

// CloseRlmChildren closes the supervisor-backed child tree after the runtime is
// retired. Close failure is returned because replacement must not continue with
// stale descendants attached to the old identity.
func (w *Worker) CloseRlmChildren(reason string) error {
	engine, ok := w.Engine.(interface{ CloseRlmChildren(string) error })
	if !ok {
		return errors.New("session engine does not support child close")
	}
	return engine.CloseRlmChildren(reason)
}

// ReseedRlmChildren refreshes the bound session's child ledger before later
// replacement teardown can close the right descendants.
func (w *Worker) ReseedRlmChildren(ctx context.Context) error {
	engine, ok := w.Engine.(interface{ ReseedRlmChildren(context.Context) error })
	if !ok {
		return errors.New("session engine does not support child reseeding")
	}
	return engine.ReseedRlmChildren(ctx)
}

// BindScheduledJobs rebinds the schedule catalog to the worker's current session.
func (w *Worker) BindScheduledJobs(ctx context.Context) error {
	engine, ok := w.Engine.(*AgentSessionEngine)
	if !ok {
		return nil
	}
	binding := w.sessionJobBinding()
	if binding.SessionFile == "" {
		return nil
	}
	return engine.BindScheduledJobs(ctx, binding)
}

// PrewarmReplacementSession starts a deduplicated asynchronous runtime build.
func (w *Worker) PrewarmReplacementSession() {
	engine, ok := w.Engine.(interface {
		ResolveModel() (types.Model, error)
		EnsureCoreSessionAsync(context.Context, types.Model) error
	})
	if !ok {
		return
	}
	go func() {
		model, err := engine.ResolveModel()
		if err == nil {
			_ = engine.EnsureCoreSessionAsync(context.Background(), model)
		}
	}()
}

// RebindWorkerCWD updates both the worker snapshot and engine cwd resolver.
func (w *Worker) RebindWorkerCWD(cwd string) error {
	loop, releaseLoop := w.acquireSessionLoop()
	defer releaseLoop()
	if err := loop.Do(context.Background(), func(core *SessionCore) error {
		if core == nil {
			return errors.New("session core is unavailable")
		}
		core.CWD = cwd
		return nil
	}); err != nil {
		return err
	}
	if engine, ok := w.Engine.(interface{ SetCWD(string) }); ok {
		engine.SetCWD(cwd)
	}
	return nil
}

// OutstandingBackgroundJobs counts live kernel bash handles, running persistent
// shells, and completion notices that are queued but not yet delivered.
func (w *Worker) OutstandingBackgroundJobs() uint64 {
	var live int
	if engine, ok := w.Engine.(interface{ LiveHandles() *BuiltHandles }); ok {
		if handles := engine.LiveHandles(); handles != nil && handles.BackgroundBashProbe != nil {
			live = handles.BackgroundBashProbe()
		}
	}
	snapshot := w.coreSnapshot()
	// Persistent shells outlive the kernel, so they are not among its handles.
	return uint64(live+runningPersistentShells(w.Config.AgentDir, snapshot.SessionID)) + snapshot.queuedBashCompletions
}

// HandleAbortCompaction cancels either manual or automatic compaction.
func (w *Worker) HandleAbortCompaction() DaemonResponse {
	const command = "abort_compaction"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	engine, ok := w.Engine.(interface{ AbortCompaction() bool })
	if !ok {
		return responseFailure(nil, command, "Compaction cancellation is unavailable", nil)
	}
	aborted := engine.AbortCompaction()
	return responseSuccess(nil, command, map[string]any{"aborted": aborted})
}

// HandleWaitForIdleWithPayload honors the optional descendant-run barrier.
func (w *Worker) HandleWaitForIdleWithPayload(ctx context.Context, payload json.RawMessage) DaemonResponse {
	var request struct {
		WaitForRLMQuiescence bool `json:"waitForRlmQuiescence"`
	}
	if err := json.Unmarshal(payload, &request); err != nil {
		return responseFailure(nil, "wait_for_idle", err.Error(), nil)
	}
	if err := w.WaitUntilQuiescent(ctx, request.WaitForRLMQuiescence); err != nil {
		return responseFailure(nil, "wait_for_idle", err.Error(), nil)
	}
	return responseSuccess(nil, "wait_for_idle", nil)
}

// HandleWaitForHeadlessCompletionWithPayload returns autonomous accounting after
// the requested idle/child-settle barrier has completed.
func (w *Worker) HandleWaitForHeadlessCompletionWithPayload(ctx context.Context, payload json.RawMessage) DaemonResponse {
	const command = "wait_for_headless_completion"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var request struct {
		WaitForRLMQuiescence bool `json:"waitForRlmQuiescence"`
	}
	if err := json.Unmarshal(payload, &request); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	if err := w.WaitUntilQuiescent(ctx, request.WaitForRLMQuiescence); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	status := core.DisabledAutonomousStatus()
	if engine, ok := w.Engine.(interface {
		AutonomousStatus() core.AgentAutonomousStatus
	}); ok {
		status = engine.AutonomousStatus()
	}
	raw, err := json.Marshal(status)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	data["outstandingBackgroundJobs"] = w.OutstandingBackgroundJobs()
	return responseSuccess(nil, command, data)
}

// RefreshReplacedSessionState applies persisted child identity to the engine
// after a session file has been moved onto this worker.
func (w *Worker) RefreshReplacedSessionState(ctx context.Context) error {
	engine, ok := w.Engine.(interface {
		ClearSessionClosed()
		ConfigureRLMIdentity(RlmSessionIdentity) error
	})
	if !ok {
		return errors.New("session engine does not support replacement identity")
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	var depth uint32
	var sessionID, sessionFile, cwd string
	var childScript *string
	if err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return errors.New("session core is unavailable")
		}
		if session.Store != nil {
			if persisted := session.Store.RLMDepth(); persisted != nil {
				depth = *persisted
			}
			sessionID, sessionFile = session.Store.SessionID(), session.Store.Path
		}
		cwd, childScript = session.CWD, cloneString(session.ChildScript)
		session.RLMDepth = depth
		return nil
	}); err != nil {
		return err
	}
	engine.ClearSessionClosed()
	identity := RlmSessionIdentity{RLMDepth: depth, CWD: &cwd, SessionID: &sessionID, ChildScript: childScript}
	if sessionFile != "" {
		identity.SessionFile = &sessionFile
	}
	if err := engine.ConfigureRLMIdentity(identity); err != nil {
		return err
	}
	w.refreshAgentMessageIdentity()
	if err := w.ReseedRlmChildren(ctx); err != nil {
		return err
	}
	return w.BindScheduledJobs(ctx)
}

func isActiveGoal(value any) bool {
	raw, err := json.Marshal(value)
	if err != nil {
		return false
	}
	var state struct {
		Status string `json:"status"`
	}
	return json.Unmarshal(raw, &state) == nil && state.Status == "active"
}

// resumeQueuedInput releases the compaction suspension and signals both the
// queue pump and any owed autonomous continuation.
func (w *Worker) resumeQueuedInput() {
	loop, release := w.acquireSessionLoop()
	defer release()
	w.recoveryMu.Lock()
	err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return errors.New("session core is unavailable")
		}
		if journal := w.recoveryJournal; journal != nil && session.QueuedInputSuspended {
			var sessionID string
			var sessionFile *string
			if session.Store != nil {
				sessionID, sessionFile = session.Store.Header.ID, &session.Store.Path
			}
			if err := journal.RecordQueueState(session.ActiveSessionID, sessionID, sessionFile, session.Busy || len(session.steeringItems()) != 0 || len(session.followUpItems()) != 0, "queue_resumed", false); err != nil {
				return err
			}
		}
		session.QueuedInputSuspended = false
		return nil
	})
	w.recoveryMu.Unlock()
	if err != nil {
		log.Printf("beehive: queue resume checkpoint failed: %v", err)
		return
	}
	w.wakeQueuedInput()
}

func (w *Worker) wakeQueuedInput() {
	w.signalStateChanged()
	select {
	case w.Work <- struct{}{}:
	default:
	}
	if engine, ok := w.Engine.(interface{ RetryGoalContinuation() bool }); ok {
		engine.RetryGoalContinuation()
	}
	if engine, ok := w.Engine.(interface{ RetryOwedAutonomousContinuation(context.Context) bool }); ok {
		engine.RetryOwedAutonomousContinuation(context.Background())
	}
}

// HandleKill closes a worker session in Rust lifecycle order: close admission,
// cancel reason-specific jobs and child sessions, archive when applicable, then
// abort/settle the turn before kernel teardown.
func (w *Worker) HandleKill(ctx context.Context, payload json.RawMessage) DaemonResponse {
	const command = "kill"
	reason := KillCloseReasonFromPayload(payload)
	if engine, ok := w.Engine.(interface{ MarkSessionClosed() }); ok {
		engine.MarkSessionClosed()
	}
	w.sideQuestions.AbortAllAndSettle(SideQuestionSettleTimeout)
	if jobs, ok := w.Engine.(interface {
		CancelKillJobs(context.Context, KillCloseReason) error
	}); ok {
		if err := jobs.CancelKillJobs(ctx, reason); err != nil {
			return responseFailure(nil, command, err.Error(), nil)
		}
	} else if reason != KillReasonShutdown {
		return responseFailure(nil, command, "Session job cancellation is unavailable", nil)
	}
	if jobs, ok := w.Engine.(interface{ UnbindScheduledJobs() }); ok {
		jobs.UnbindScheduledJobs()
	}
	if err := w.CloseRlmChildren(string(reason.SessionClosedReason())); err != nil {
		// Child close failures are intentionally best effort, matching Rust.
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	var lease *SessionLease
	if err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return errors.New("session core is unavailable")
		}
		if reason != KillReasonShutdown && session.Store != nil {
			state, _ := json.Marshal(map[string]string{"status": "archived"})
			if _, err := session.Store.PersistEntry("session_state", map[string]json.RawMessage{"state": state}, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
				return err
			}
		}
		lease = w.sessionLease
		session.Created = false
		session.AbortRequested, session.TurnCancelled = true, true
		session.setQueues(nil, nil)
		session.QueuedInputSuspended = false
		close(w.stateChanged)
		w.stateChanged = make(chan struct{})
		return nil
	}); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}

	w.checkpointQueueRecovery(QueueCheckpoint{Operation: reason.RecoveryOperation()})
	select {
	case w.Work <- struct{}{}:
	default:
	}
	if engine, ok := w.Engine.(interface{ AbortCompaction() bool }); ok {
		engine.AbortCompaction()
	}
	w.Engine.AbortInFlightTurn()
	if err := w.WaitForSettled(ctx); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	if engine, ok := w.Engine.(interface{ DisposeKernel(context.Context) error }); ok {
		if err := engine.DisposeKernel(ctx); err != nil {
			return responseFailure(nil, command, err.Error(), nil)
		}
	}
	snapshot := w.coreSnapshot()
	activeSessionID := snapshot.ActiveSessionID
	w.emitEngineWorkerEvent(map[string]any{"type": "session_closed", "activeSessionId": activeSessionID, "reason": reason.SessionClosedReason()})
	w.recoveryMu.Lock()
	journal, journalErr := w.recoveryJournalLocked()
	w.recoveryMu.Unlock()
	if journalErr != nil {
		return responseFailure(nil, command, journalErr.Error(), nil)
	}
	if journal != nil {
		sessionID := activeSessionID
		var sessionFile *string
		if snapshot.storeSlot != nil {
			sessionID = snapshot.SessionID
			path := snapshot.SessionFilePath
			sessionFile = &path
		}
		if err := journal.Record(activeSessionID, sessionID, sessionFile, false, reason.RecoveryOperation()); err != nil {
			return responseFailure(nil, command, err.Error(), nil)
		}
	}
	if lease != nil {
		if err := loop.Do(context.Background(), func(*SessionCore) error {
			if w.sessionLease == lease {
				w.sessionLease = nil
			}
			return nil
		}); err != nil {
			return responseFailure(nil, command, err.Error(), nil)
		}
		lease.Release()
	}
	w.herdr.Release()
	return responseSuccess(nil, command, nil)
}
