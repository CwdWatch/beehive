package daemon

type heartbeatWithdrawal int

const (
	withdrawInboxHeartbeat heartbeatWithdrawal = iota
	withdrawAllHeartbeatRows
)

// WithdrawHeartbeat removes waiting fires for one job and refreshes their wake rows.
func (w *Worker) WithdrawHeartbeat(jobID string) bool {
	return w.withdrawHeartbeat(jobID, withdrawInboxHeartbeat)
}

// withdrawHeartbeat updates the inbox and, when requested, direct queue rows in
// one worker transition so the serial runner cannot pick up a stale row between them.
func (w *Worker) withdrawHeartbeat(jobID string, scope heartbeatWithdrawal) bool {
	if w == nil {
		return false
	}
	engine, _ := w.Engine.(*AgentSessionEngine)
	w.recoveryMu.Lock()
	defer w.recoveryMu.Unlock()
	journal := w.recoveryJournal
	if w.recoveryJournalReady {
		journal, _ = w.recoveryJournalLocked()
	}
	w.lockCore()
	if w.Core == nil {
		w.unlockCore()
		return false
	}
	removed, changed := false, false
	if engine != nil {
		engine.inboxMu.Lock()
		if inbox := engine.inbox; inbox != nil {
			removed = len(inbox.WithdrawHeartbeat(jobID)) != 0
			if removed {
				changed = refreshAgentInboxRowsLocked(engine, inbox, w.Core)
			}
		}
		engine.inboxMu.Unlock()
	}
	if scope == withdrawAllHeartbeatRows {
		key := "heartbeat:" + jobID
		remove := func(queue []QueuedItem) []QueuedItem {
			kept := queue[:0]
			for _, item := range queue {
				if item.QueueKey != nil && *item.QueueKey == key {
					removed = true
					if item.Done != nil {
						item.Done <- TurnSettle{Kind: TurnWithdrawn, Text: QueuedPromptDeleted}
						close(item.Done)
					}
					continue
				}
				kept = append(kept, item)
			}
			return kept
		}
		w.Core.setQueue(LaneSteering, remove(w.Core.steeringItems()))
		w.Core.setQueue(LaneFollowUp, remove(w.Core.followUpItems()))
	}
	if removed {
		w.clearWithdrawnProgressNoteLocked()
		if journal != nil {
			busy := w.Core.Busy || len(w.Core.steeringItems()) != 0 || len(w.Core.followUpItems()) != 0
			_ = w.recordInboxQueue(journal, "queue_purged", busy, w.Core.steeringItems(), w.Core.followUpItems())
		}
	}
	w.unlockCore()
	if changed {
		w.notifyInboxWork()
	}
	if changed || removed {
		w.signalStateChanged()
	}
	return removed
}
