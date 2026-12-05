package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

// NotifyChildStateChanged wakes child-settle waiters after a registry update.
func (e *AgentSessionEngine) NotifyChildStateChanged() {
	e.childStateMu.Lock()
	if e.childStateChanged == nil {
		e.childStateChanged = make(chan struct{})
		e.childStateMu.Unlock()
		return
	}
	close(e.childStateChanged)
	e.childStateChanged = make(chan struct{})
	e.childStateMu.Unlock()
}

// WaitForChildSettle waits until every tracked RLM child has exited.
func (e *AgentSessionEngine) WaitForChildSettle(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for {
		e.childStateMu.Lock()
		if e.childStateChanged == nil {
			e.childStateChanged = make(chan struct{})
		}
		changed := e.childStateChanged
		e.childStateMu.Unlock()
		if e.children == nil || !e.children.AnyRunning() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

// CancelRlmChildRun reports whether a child cancellation was confirmed by the worker.
func (e *AgentSessionEngine) CancelRlmChildRun(childID string) bool {
	if e.children == nil || !e.children.Cancel(childID) {
		return false
	}
	e.NotifyChildStateChanged()
	return true
}

// DeleteRlmSubagent deletes one inactive child, returning the TS outcome label.
func (e *AgentSessionEngine) DeleteRlmSubagent(childID string) (string, error) {
	if e.children == nil {
		return "not_found", nil
	}
	children, err := e.children.ListSubagents()
	if err != nil {
		return "", err
	}
	found := false
	for _, child := range children {
		if child.RlmChildID == childID {
			found = true
			break
		}
	}
	if !found {
		return "not_found", nil
	}
	result, err := e.children.DeleteSubagent(childID)
	if err != nil {
		return "", err
	}
	if result.Outcome == nil {
		return "not_found", nil
	}
	return *result.Outcome, nil
}

// CloseRlmChildren asks the supervisor to stop every active child worker.
func (e *AgentSessionEngine) CloseRlmChildren(reason string) error {
	if e.children == nil {
		return nil
	}
	closeReason := ChildCloseReason(reason)
	switch closeReason {
	case ChildCloseKilled, ChildCloseShutdown, ChildCloseReplaced:
	default:
		return fmt.Errorf("unsupported RLM child close reason %q", reason)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var failures []error
	for _, snapshot := range e.children.ChildSnapshots() {
		e.children.mu.RLock()
		record := e.children.records[snapshot.ChildID]
		e.children.mu.RUnlock()
		if record == nil {
			continue
		}
		record.ensureRLMState()
		record.renameLock.Lock()
		if record.Retirement.Finished() || record.Retirement.ClosedByParent() {
			record.renameLock.Unlock()
			continue
		}
		wasRunning := record.State.IsRunning()
		record.Retirement.Apply(RetirementEvent{Kind: "begin_close"})
		if wasRunning {
			record.State.Apply(RunEvent{Kind: "cancel"})
		}
		if record.ActiveSessionID == "" {
			record.Retirement = LiveRetirement()
			if wasRunning {
				record.State.Apply(RunEvent{Kind: "cancel_refused"})
			}
			e.children.EmitChildUpdate(record.ChildID)
			failures = append(failures, fmt.Errorf("close child %s: missing active session id", record.ChildID))
			record.renameLock.Unlock()
			continue
		}
		e.children.emitChildUsage(record, false)
		err := e.children.killChild(ctx, record.ActiveSessionID, closeReason)
		unknownSession := err != nil && strings.Contains(strings.ToLower(err.Error()), "unknown active session")
		if err != nil && !unknownSession {
			record.Retirement = LiveRetirement()
			if wasRunning {
				record.State.Apply(RunEvent{Kind: "cancel_refused"})
			}
			e.children.EmitChildUpdate(record.ChildID)
			failures = append(failures, fmt.Errorf("close child %s: %w", record.ChildID, err))
			record.renameLock.Unlock()
			continue
		}
		record.Retirement.Apply(RetirementEvent{Kind: "kill_confirmed", Intent: RetirementIntent{Kind: "close", WasRunning: wasRunning}})
		if wasRunning && closeReason == ChildCloseKilled {
			e.children.RecordCloseCancel(record.ChildID)
		}
		e.children.emitChildUsage(record, true)
		e.children.finishRetirement(record)
		record.renameLock.Unlock()
	}
	e.children.NotifySettled()
	e.children.PublishRunning(e.children.AnyRunning())
	e.NotifyChildStateChanged()
	return errors.Join(failures...)
}

// ReseedRlmChildren refreshes the local child roster from the supervisor.
func (e *AgentSessionEngine) ReseedRlmChildren(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if e.children == nil {
		return nil
	}
	sessionsDir := ""
	if e.config.SessionDir != nil {
		sessionsDir = *e.config.SessionDir
	}
	ledger := NewRLMChildLedger(e.config.AgentDir, sessionsDir)
	if err := e.children.ReseedFromLedger(ledger); err != nil {
		return fmt.Errorf("reseed RLM children: %w", err)
	}
	e.NotifyChildStateChanged()
	return ctx.Err()
}

// BindScheduledJobs rebinds persisted job artifacts to the active session identity.
func (e *AgentSessionEngine) BindScheduledJobs(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if e.config.CronStore == nil {
		return nil
	}
	handles := e.BuiltHandles()
	if handles == nil || handles.Goal.Session == nil {
		return errors.New("scheduled jobs require a built session")
	}
	session := handles.Goal.Session
	active := ""
	if e.config.SupervisorLink != nil {
		active = e.config.SupervisorLink.ActiveSessionID
	}
	binding := SessionJobBinding{ActiveSessionID: active, SessionID: session.GetSessionID(), SessionFile: session.SessionFile(), Cwd: e.CWD()}
	return bindCreateScheduledJobs(ctx, e.config.CronStore, binding)
}

// UnbindScheduledJobs leaves durable jobs in the shared store; their daemon-global dispatcher is not session-owned.
func (e *AgentSessionEngine) UnbindScheduledJobs() {}

// CancelKillJobs cancels jobs owned by a session being killed or replaced.
func (e *AgentSessionEngine) CancelKillJobs(ctx context.Context, reason KillCloseReason) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if e.config.CronStore == nil || e.config.CronStore.Store == nil {
		return nil
	}
	if reason == KillReasonShutdown {
		return nil
	}
	active := ""
	if e.config.SupervisorLink != nil {
		active = e.config.SupervisorLink.ActiveSessionID
	}
	if reason == KillReasonReplaced {
		if active == "" {
			return nil
		}
		_, err := e.config.CronStore.Store.CancelRlmHeartbeatsForSession(active, core.NowMillis())
		if err != nil {
			return fmt.Errorf("cancel RLM heartbeats for %s: %w", reason.SessionClosedReason(), err)
		}
		return nil
	}
	if reason != KillReasonKilled {
		return fmt.Errorf("unsupported kill close reason %d", reason)
	}
	handles := e.BuiltHandles()
	var sessionID, sessionFile *string
	if handles != nil && handles.Goal.Session != nil {
		session := handles.Goal.Session
		id, file := session.GetSessionID(), session.SessionFile()
		sessionID, sessionFile = &id, &file
	}
	var activeSessionID *string
	if active != "" {
		activeSessionID = &active
	}
	if activeSessionID == nil && sessionID == nil && sessionFile == nil {
		return nil
	}
	filter := core.CancelJobsFilter{ActiveSessionID: activeSessionID, SessionID: sessionID, SessionFile: sessionFile}
	if _, err := e.config.CronStore.Store.CancelJobsForSession(filter, core.NowMillis()); err != nil {
		return fmt.Errorf("cancel scheduled jobs for %s: %w", reason.SessionClosedReason(), err)
	}
	return nil
}

// SetManualCompactionAbort installs the cancellation callback for an explicit compaction.
func (e *AgentSessionEngine) SetManualCompactionAbort(cancel func()) *autoCompactionAbortController {
	controller := &autoCompactionAbortController{cancel: cancel}
	e.wiringMu.Lock()
	e.manualCompactionAbort = controller
	e.wiringMu.Unlock()
	return controller
}

func (e *AgentSessionEngine) clearManualCompactionAbort(controller *autoCompactionAbortController) {
	e.wiringMu.Lock()
	if e.manualCompactionAbort == controller {
		e.manualCompactionAbort = nil
	}
	e.wiringMu.Unlock()
}

// AbortCompaction cancels both an active manual and an active automatic compaction.
func (e *AgentSessionEngine) AbortCompaction() bool {
	e.wiringMu.RLock()
	manual, automatic := e.manualCompactionAbort, e.autoCompactionAbort
	e.wiringMu.RUnlock()
	if manual != nil {
		manual.abort()
	}
	if automatic != nil {
		automatic.abort()
	}
	return manual != nil || automatic != nil
}
