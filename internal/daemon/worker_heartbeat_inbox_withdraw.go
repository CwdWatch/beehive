package daemon

import (
	"encoding/json"
	"fmt"

	"github.com/csmoke66/beehive/internal/core"
)

type heartbeatWithdrawal int

const (
	withdrawInboxHeartbeat heartbeatWithdrawal = iota
	withdrawAllHeartbeatRows
)

// WithdrawHeartbeat removes waiting fires for one job and refreshes their wake rows.
func (w *Worker) WithdrawHeartbeat(jobID string) (bool, error) {
	return w.withdrawHeartbeat(jobID, withdrawInboxHeartbeat)
}

// withdrawHeartbeat updates the inbox and, when requested, direct queue rows in
// one worker transition so the serial runner cannot pick up a stale row between them.
func (w *Worker) withdrawHeartbeat(jobID string, scope heartbeatWithdrawal) (bool, error) {
	if w == nil {
		return false, nil
	}
	engine, _ := w.Engine.(*AgentSessionEngine)
	w.recoveryMu.Lock()
	defer w.recoveryMu.Unlock()
	journal := w.recoveryJournal
	if w.recoveryJournalReady {
		var err error
		journal, err = w.recoveryJournalLocked()
		if err != nil {
			return false, fmt.Errorf("open recovery journal: %w", err)
		}
	}
	w.lockCore()
	if w.Core == nil {
		w.unlockCore()
		return false, nil
	}
	if w.mailbox != nil {
		var ids []string
		queued := make(map[string]bool)
		for _, lane := range [][]QueuedItem{w.Core.steeringItems(), w.Core.followUpItems()} {
			for _, item := range lane {
				if item.InputID != "" {
					queued[item.InputID] = true
				}
			}
		}
		for _, input := range w.mailbox.Pending() {
			if input.Kind == "queue" && scope == withdrawAllHeartbeatRows && queued[input.ID] {
				var record WorkerQueueItemRecord
				if err := json.Unmarshal(input.Message, &record); err != nil {
					w.unlockCore()
					return false, fmt.Errorf("decode queued input: %w", err)
				}
				if record.QueueKey != nil && *record.QueueKey == "heartbeat:"+jobID {
					ids = append(ids, input.ID)
				}
				continue
			}
			if input.Kind != "inbox" {
				continue
			}
			var saved mailboxInboxNotice
			if err := json.Unmarshal(input.Message, &saved); err != nil {
				w.unlockCore()
				return false, fmt.Errorf("decode inbox input: %w", err)
			}
			if saved.Notice.Class == core.InboxClassHeartbeat && saved.Notice.Sender != nil && *saved.Notice.Sender == jobID {
				ids = append(ids, input.ID)
			}
		}
		if err := w.mailbox.WithdrawMany(ids); err != nil {
			w.unlockCore()
			return false, fmt.Errorf("persist heartbeat withdrawal: %w", err)
		}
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
	var checkpointErr error
	if removed {
		w.clearWithdrawnProgressNoteLocked()
		if journal != nil {
			busy := w.Core.Busy || len(w.Core.steeringItems()) != 0 || len(w.Core.followUpItems()) != 0
			checkpointErr = w.recordInboxQueue(journal, "queue_purged", busy, w.Core.steeringItems(), w.Core.followUpItems())
		}
	}
	w.unlockCore()
	if changed {
		w.notifyInboxWork()
	}
	if changed || removed {
		w.signalStateChanged()
	}
	if checkpointErr != nil {
		return removed, fmt.Errorf("persist heartbeat queue withdrawal: %w", checkpointErr)
	}
	return removed, nil
}
