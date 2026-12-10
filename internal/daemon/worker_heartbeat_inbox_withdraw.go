package daemon

import (
	"context"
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
	journal := w.recoveryJournal
	if w.recoveryJournalReady {
		var err error
		journal, err = w.recoveryJournalLocked()
		if err != nil {
			w.recoveryMu.Unlock()
			return false, fmt.Errorf("open recovery journal: %w", err)
		}
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	var removed, changed, clearProgress bool
	var checkpointErr error
	var completions []chan TurnSettle
	if err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return nil
		}
		if w.mailbox != nil {
			var ids []string
			queued := make(map[string]bool)
			for _, lane := range [][]QueuedItem{session.steeringItems(), session.followUpItems()} {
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
						return fmt.Errorf("decode queued input: %w", err)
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
					return fmt.Errorf("decode inbox input: %w", err)
				}
				if saved.Notice.Class == core.InboxClassHeartbeat && saved.Notice.Sender != nil && *saved.Notice.Sender == jobID {
					ids = append(ids, input.ID)
				}
			}
			if err := w.mailbox.WithdrawMany(ids); err != nil {
				return fmt.Errorf("persist heartbeat withdrawal: %w", err)
			}
		}
		if engine != nil {
			engine.inboxMu.Lock()
			if inbox := engine.inbox; inbox != nil {
				removed = len(inbox.WithdrawHeartbeat(jobID)) != 0
				if removed {
					changed = refreshAgentInboxRowsLocked(engine, inbox, session)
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
							completions = append(completions, item.Done)
						}
						continue
					}
					kept = append(kept, item)
				}
				return kept
			}
			session.setQueue(LaneSteering, remove(session.steeringItems()))
			session.setQueue(LaneFollowUp, remove(session.followUpItems()))
		}
		if removed {
			clearProgress = shouldClearWithdrawnProgressNote(session)
			if journal != nil {
				busy := session.Busy || len(session.steeringItems()) != 0 || len(session.followUpItems()) != 0
				checkpointErr = w.recordInboxQueue(journal, "queue_purged", busy, session.steeringItems(), session.followUpItems())
			}
		}

		if changed || removed {
			close(w.stateChanged)
			w.stateChanged = make(chan struct{})
		}
		return nil
	}); err != nil {
		w.recoveryMu.Unlock()
		return false, err
	}
	w.recoveryMu.Unlock()
	if clearProgress {
		w.clearWithdrawnProgressNoteAfterTransition()
	}
	for _, done := range completions {
		done <- TurnSettle{Kind: TurnWithdrawn, Text: QueuedPromptDeleted}
		close(done)
	}

	if changed {
		w.notifyInboxWork()
	}
	if checkpointErr != nil {
		return removed, fmt.Errorf("persist heartbeat queue withdrawal: %w", checkpointErr)
	}
	return removed, nil
}
