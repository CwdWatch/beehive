package daemon

// WithdrawHeartbeat removes waiting fires for one job and refreshes their wake rows.
func (w *Worker) WithdrawHeartbeat(jobID string) bool {
	if w == nil {
		return false
	}
	engine, ok := w.Engine.(*AgentSessionEngine)
	if !ok || engine == nil {
		return false
	}
	inbox := engine.Inbox()
	if inbox == nil {
		return false
	}
	w.recoveryMu.Lock()
	defer w.recoveryMu.Unlock()
	var journal *WorkerRecoveryJournal
	if w.recoveryJournalReady {
		journal, _ = w.recoveryJournalLocked()
	}
	w.Mu.Lock()
	if w.Core == nil {
		w.Mu.Unlock()
		return false
	}
	engine.inboxMu.Lock()
	if engine.inbox != inbox {
		engine.inboxMu.Unlock()
		w.Mu.Unlock()
		return false
	}
	removed := len(inbox.WithdrawHeartbeat(jobID)) != 0
	changed := false
	if removed {
		changed = refreshAgentInboxRowsLocked(engine, inbox, w.Core)
	}
	engine.inboxMu.Unlock()
	if removed {
		w.clearWithdrawnProgressNoteLocked()
		if journal != nil {
			busy := w.Core.Busy || len(w.Core.Steering) != 0 || len(w.Core.FollowUp) != 0
			_ = w.recordInboxQueue(journal, "queue_purged", busy, w.Core.Steering, w.Core.FollowUp)
		}
	}
	w.Mu.Unlock()
	if changed {
		w.notifyInboxWork()
		w.signalStateChanged()
	}
	return removed
}
