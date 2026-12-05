package daemon

import (
	"context"
	"encoding/json"
	"time"

	"github.com/csmoke66/beehive/internal/types"

	"github.com/csmoke66/beehive/internal/core"
)

const InboxReminderDisabledPollMS uint64 = 60_000

type InboxReadHook func(*core.SessionInbox)

func (e *AgentSessionEngine) SetInbox(inbox *core.SessionInbox) {
	e.inboxMu.Lock()
	e.inbox = inbox
	e.inboxArrivals = nil
	e.inboxMu.Unlock()
}

func (e *AgentSessionEngine) ClearInbox() {
	e.inboxMu.Lock()
	e.inbox = nil
	e.inboxArrivals = nil
	e.inboxMu.Unlock()
}

func (e *AgentSessionEngine) Inbox() *core.SessionInbox {
	e.inboxMu.Lock()
	defer e.inboxMu.Unlock()
	return e.inbox
}

func (e *AgentSessionEngine) SetInboxReadHook(hook InboxReadHook) {
	e.inboxMu.Lock()
	e.inboxReadHook = hook
	e.inboxMu.Unlock()
}

func (e *AgentSessionEngine) InboxReadHook() InboxReadHook {
	e.inboxMu.Lock()
	defer e.inboxMu.Unlock()
	return e.inboxReadHook
}

func (e *AgentSessionEngine) IsLiveInbox(inbox *core.SessionInbox) bool {
	e.inboxMu.Lock()
	defer e.inboxMu.Unlock()
	return inbox != nil && e.inbox == inbox
}

// PushToLiveInbox serializes the identity check and durable append with retirement.
func (e *AgentSessionEngine) PushToLiveInbox(inbox *core.SessionInbox, notice core.InboxNotice, atMS uint64) (core.InboxMessage, bool) {
	e.inboxMu.Lock()
	defer e.inboxMu.Unlock()
	if inbox == nil || e.inbox != inbox {
		return core.InboxMessage{}, false
	}
	message := inbox.Push(notice, atMS)
	e.inboxArrivals = append(e.inboxArrivals, message)
	return message, true
}

func (e *AgentSessionEngine) inboxArrivalBatch(inbox *core.SessionInbox) ([]core.InboxMessage, bool) {
	e.inboxMu.Lock()
	defer e.inboxMu.Unlock()
	if inbox == nil || e.inbox != inbox {
		return nil, false
	}
	return append([]core.InboxMessage(nil), e.inboxArrivals...), true
}

func (e *AgentSessionEngine) setInboxArrivalBatch(inbox *core.SessionInbox, batch []core.InboxMessage) bool {
	e.inboxMu.Lock()
	defer e.inboxMu.Unlock()
	if inbox == nil || e.inbox != inbox {
		return false
	}
	e.inboxArrivals = append(e.inboxArrivals[:0], batch...)
	return true
}

func inbox_enabled(cwd, agentDir string) bool {
	settings := core.NewSettingsManager(core.NewFileSettingsStorage(cwd, agentDir))
	return settings.GetAgentInboxEnabled()
}

func reminder_interval_ms(cwd, agentDir string) uint64 {
	settings := core.NewSettingsManager(core.NewFileSettingsStorage(cwd, agentDir))
	return settings.GetAgentInboxReminderIntervalMs()
}

// spawn_inbox_reminder keeps polling while reminders are disabled or a session is closed,
// since the worker can later host another session.
func spawn_inbox_reminder(ctx context.Context, engine *AgentSessionEngine, worker *Worker) {
	go func() {
		for {
			if engine == nil || worker == nil {
				return
			}
			interval := reminder_interval_ms(engine.config.CWD, engine.config.AgentDir)
			wait := interval
			if wait == 0 {
				wait = InboxReminderDisabledPollMS
			}
			timer := time.NewTimer(time.Duration(wait) * time.Millisecond)
			select {
			case <-ctx.Done():
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				return
			case <-timer.C:
			}
			if interval == 0 || reminder_interval_ms(engine.config.CWD, engine.config.AgentDir) == 0 {
				continue
			}
			if engine.SessionIsClosed() {
				continue
			}
			inbox := engine.Inbox()
			if inbox == nil || !inbox_enabled(engine.config.CWD, engine.config.AgentDir) {
				continue
			}
			worker.AdmitInboxReminder(inbox, engine)
		}
	}()
}

// AdmitInboxReminder coalesces one unread-reminder row under the worker queue lock.
func (w *Worker) AdmitInboxReminder(inbox *core.SessionInbox, engine *AgentSessionEngine) {
	if w == nil || w.Core == nil || inbox == nil || engine == nil {
		return
	}
	w.recoveryMu.Lock()
	defer w.recoveryMu.Unlock()
	var journal *WorkerRecoveryJournal
	if w.Config.RecoveryJournalPath != "" {
		opened, err := OpenWorkerRecoveryJournal(w.Config.RecoveryJournalPath)
		if err == nil {
			journal = opened
			defer journal.Close()
		}
	}
	w.Mu.Lock()
	defer w.Mu.Unlock()
	if engine.SessionIsClosed() || !engine.IsLiveInbox(inbox) || w.Core.Busy || w.Core.BackgroundWakesPaused() {
		return
	}
	if journal != nil && inbox.DeliverFullMailbox(func(text string) bool {
		row := inboxNoticeRow(text, types.InboxNoticeClassArrival, uint64(time.Now().UnixMilli()))
		item := QueuedItem{Message: text, Priority: PriorityPinned, Preview: inboxStringPtr("Full inbox: all messages"), CustomMessage: row, QueueVisible: w.Core.Busy, Policy: TurnInjected}
		if w.Core.Busy {
			item.Policy = TurnQueued
		}
		steering := append([]QueuedItem{item}, w.Core.Steering...)
		steering = removeInboxWakeRows(steering)
		followUp := removeInboxWakeRows(w.Core.FollowUp)
		if err := w.recordInboxQueue(journal, "steer_queued", true, steering, followUp); err != nil {
			return false
		}
		w.Core.Steering = steering
		w.Core.FollowUp = followUp
		return true
	}) {
		w.notifyInboxWork()
		return
	}
	_, message, ok := core.UnreadInboxReminder(inbox.WaitingMessages())
	if !ok {
		return
	}
	message = inbox.WithPersistenceErrorClause(message)
	w.Core.Steering = removeInboxReminderRows(w.Core.Steering)
	w.Core.FollowUp = removeInboxReminderRows(w.Core.FollowUp)
	w.Core.Steering = append(w.Core.Steering, QueuedItem{Priority: PriorityBackground, Preview: inboxStringPtr("Inbox reminder"), Message: message, CustomMessage: inboxNoticeRow(message, types.InboxNoticeClassReminder, uint64(time.Now().UnixMilli())), QueueKey: inboxStringPtr("inbox:reminder"), Policy: TurnInjected})
	if journal != nil {
		_ = w.checkpointInboxQueue(journal, "steer_queued", false)
	}
	w.notifyInboxWork()
}

func inboxNoticeRow(text, class string, timestamp uint64) json.RawMessage {
	row, _ := json.Marshal(map[string]any{"role": "custom", "customType": types.InboxNoticeCustomType, "content": text, "display": true, "details": map[string]string{"sender": types.InboxNoticeSender, "class": class}, "timestamp": timestamp})
	return row
}

func removeInboxWakeRows(items []QueuedItem) []QueuedItem {
	return removeInboxRows(items, "inbox:arrival", "inbox:reminder")
}

func removeInboxReminderRows(items []QueuedItem) []QueuedItem {
	return removeInboxRows(items, "inbox:reminder")
}

func removeInboxRows(items []QueuedItem, keys ...string) []QueuedItem {
	keep := items[:0]
	for _, item := range items {
		remove := false
		for _, key := range keys {
			if item.QueueKey != nil && *item.QueueKey == key {
				remove = true
				break
			}
		}
		if !remove {
			keep = append(keep, item)
		}
	}
	return keep
}

func (w *Worker) checkpointInboxQueue(journal *WorkerRecoveryJournal, operation string, busy bool) error {
	return w.recordInboxQueue(journal, operation, busy, w.Core.Steering, w.Core.FollowUp)
}

func (w *Worker) recordInboxQueue(journal *WorkerRecoveryJournal, operation string, busy bool, steering, followUp []QueuedItem) error {
	sessionID := ""
	var sessionFile *string
	if w.Core.Store != nil {
		sessionID = w.Core.Store.Header.ID
		sessionFile = &w.Core.Store.Path
	}
	return journal.RecordQueueCheckpoint(w.Core.ActiveSessionID, sessionID, sessionFile, busy, operation, queueLaneRecords(steering), queueLaneRecords(followUp), w.Core.QueuedInputSuspended)
}

func inboxStringPtr(value string) *string { return &value }

func (w *Worker) refreshInboxReminderRows(engine *AgentSessionEngine, inbox *core.SessionInbox) {
	if w == nil || w.Core == nil || engine == nil || inbox == nil {
		return
	}
	w.recoveryMu.Lock()
	defer w.recoveryMu.Unlock()
	var journal *WorkerRecoveryJournal
	if w.Config.RecoveryJournalPath != "" {
		if opened, err := OpenWorkerRecoveryJournal(w.Config.RecoveryJournalPath); err == nil {
			journal = opened
			defer journal.Close()
		}
	}
	w.Mu.Lock()
	if !engine.IsLiveInbox(inbox) {
		w.Mu.Unlock()
		return
	}
	changed := (workerAgentMessageInbox{engine: engine, inbox: inbox}).RefreshWakeRows(w.Core)
	if changed && journal != nil {
		_ = w.checkpointInboxQueue(journal, "steer_queued", false)
	}
	w.Mu.Unlock()
	if changed {
		w.notifyInboxWork()
		w.signalStateChanged()
	}
}

func rerenderInboxNotice(item *QueuedItem, text string) bool {
	if item.Message == text {
		return false
	}
	item.Message = text
	var row map[string]json.RawMessage
	if json.Unmarshal(item.CustomMessage, &row) == nil {
		if content, err := json.Marshal(text); err == nil {
			row["content"] = content
			if encoded, err := json.Marshal(row); err == nil {
				item.CustomMessage = encoded
			}
		}
	}
	return true
}

func (w *Worker) notifyInboxWork() {
	select {
	case w.Work <- struct{}{}:
	default:
	}
}
