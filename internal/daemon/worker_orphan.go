package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"os"
)

func (w *Worker) SupervisorSocketPath() string { return w.Config.SupervisorSocketPath }
func (w *Worker) ShutdownRequested() bool      { return w.coreSnapshot().ShutdownRequested }
func (w *Worker) SupervisorClaimCount() int64  { return w.SupervisorClaims() }
func (w *Worker) HasOngoingSessionWork() bool {
	core := w.coreSnapshot()
	return core.Busy || core.Compacting || core.SteeringCount > 0 || core.FollowUpCount > 0
}
func (w *Worker) UserBashRunning() bool { return w.userBash != nil && w.userBash.IsRunning() }
func (w *Worker) DisposeKernel(ctx context.Context) error {
	w.Stop()
	if engine, ok := w.Engine.(interface{ DisposeKernel(context.Context) error }); ok {
		return engine.DisposeKernel(ctx)
	}
	return nil
}
func (w *Worker) RecordShutdownRecovery() error {
	loop, releaseLoop := w.acquireSessionLoop()
	defer releaseLoop()
	var activeID, sessionID string
	var sessionFile *string
	var busy, suspended bool
	var steering, followUp []QueuedItem
	if err := loop.Do(context.Background(), func(core *SessionCore) error {
		if core == nil {
			return fmt.Errorf("session core is unavailable")
		}
		activeID = core.ActiveSessionID
		if core.Store != nil {
			sessionID = core.Store.SessionID()
			if core.Store.Path != "" {
				path := core.Store.Path
				sessionFile = &path
			}
		}
		suspended = core.QueuedInputSuspended
		busy = !suspended && (len(core.steeringItems()) > 0 || len(core.followUpItems()) > 0)
		for _, item := range core.steeringItems() {
			steering = append(steering, cloneQueuedItem(item))
		}
		for _, item := range core.followUpItems() {
			followUp = append(followUp, cloneQueuedItem(item))
		}
		return nil
	}); err != nil {
		return fmt.Errorf("capture shutdown recovery: %w", err)
	}
	w.recoveryMu.Lock()
	defer w.recoveryMu.Unlock()
	journal, err := w.recoveryJournalLocked()
	if err != nil {
		return fmt.Errorf("open worker shutdown recovery journal: %w", err)
	}
	if journal == nil {
		return nil
	}
	if err := journal.RecordQueueSnapshot(activeID, queueLaneRecords(steering), queueLaneRecords(followUp), suspended); err != nil {
		return fmt.Errorf("record shutdown input snapshot: %w", err)
	}
	if err := journal.Record(activeID, sessionID, sessionFile, busy, "shutdown"); err != nil {
		return fmt.Errorf("record worker shutdown recovery: %w", err)
	}
	if !w.recoveryJournalReady {
		err := journal.Close()
		w.recoveryJournal = nil
		if err != nil {
			return fmt.Errorf("close worker shutdown recovery journal: %w", err)
		}
	}
	return nil
}
func (w *Worker) WriteRecoverySidecars() {
	core := w.coreSnapshot()
	if w.sessionLease != nil && core.SessionFilePath != "" {
		PersistInfoSidecar(core.SessionFilePath)
	}
}
func (w *Worker) CloseListenerThenCleanupSocket(ctx context.Context) error {
	return w.closeWorkerListener(ctx)
}
func (w *Worker) ExitProcess(code int)         { os.Exit(code) }
func (w *Worker) LogOrphanExit(message string) { slog.Error(message) }
