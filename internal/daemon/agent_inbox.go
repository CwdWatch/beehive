package daemon

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/types"

	"github.com/csmoke66/beehive/internal/core"
)

const InboxReminderDisabledPollMS uint64 = 60_000

type InboxReadHook func(*core.SessionInbox, string, []core.InboxMessage)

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
	inbox := e.inbox
	e.inboxMu.Unlock()
	if inbox != nil {
		inbox.SetReadHook(hook)
	}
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
	generation := w.replacementGeneration.Load()
	w.recoveryMu.Lock()
	if w.checkEngineAdmissionGeneration(generation) != nil {
		w.recoveryMu.Unlock()
		return
	}
	var journal *WorkerRecoveryJournal
	if w.recoveryJournalReady {
		journal, _ = w.recoveryJournalLocked()
	}
	loop, release := w.acquireSessionLoop()
	changed := false
	err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || w.checkEngineAdmissionGeneration(generation) != nil || engine.SessionIsClosed() || session.Busy || session.BackgroundWakesPaused() {
			return nil
		}
		engine.inboxMu.Lock()
		defer engine.inboxMu.Unlock()
		if engine.inbox != inbox || engine.SessionIsClosed() {
			return nil
		}
		waiting := inbox.WaitingMessages()
		_, message, ok := core.UnreadInboxReminder(waiting)
		if !ok {
			return nil
		}
		if journal != nil && flushFullInbox(w, journal, inbox, LaneSteering) {
			engine.inboxArrivals = nil
			changed = true
			return nil
		}
		steering := removeInboxReminderRows(append([]QueuedItem(nil), session.steeringItems()...))
		followUp := removeInboxReminderRows(append([]QueuedItem(nil), session.followUpItems()...))
		var reminderIDs []string
		for _, m := range waiting {
			switch m.Class {
			case core.InboxClassBashDone, core.InboxClassTaskDone, core.InboxClassChildExited, core.InboxClassChildFailed, core.InboxClassFactoryProgress:
				if m.MailboxID != "" {
					reminderIDs = append(reminderIDs, m.MailboxID)
				}
			}
		}
		steering = append(steering, QueuedItem{reminderIDs: reminderIDs, Priority: PriorityBackground, Preview: inboxStringPtr("Inbox reminder"), Message: message, CustomMessage: inboxNoticeRow(message, types.InboxNoticeClassReminder, uint64(time.Now().UnixMilli())), QueueKey: inboxStringPtr(InboxReminderQueueKey), Policy: TurnInjected})
		if journal != nil {
			busy := session.Busy || len(steering) != 0 || len(followUp) != 0
			if err := w.recordInboxQueue(journal, "steer_queued", busy, steering, followUp); err != nil {
				return err
			}
		}
		session.setQueues(steering, followUp)
		changed = true
		return nil
	})
	release()
	w.recoveryMu.Unlock()
	if err != nil {
		log.Printf("beehive: inbox reminder admission failed: %v", err)
		return
	}
	if changed {
		w.notifyInboxWork()
	}
}

// Preserve sibling-only provenance through queueing, transcript writes and recovery.
// A mixed batch may include a parent request, so it still needs the usual fallback.
func inboxArrivalRow(text string, batch []core.InboxMessage) map[string]any {
	row := core.CreateInboxNoticeRow(text, types.InboxNoticeClassArrival, core.NowMillis())
	for _, message := range batch {
		meta, _ := message.Meta.(map[string]any)
		if message.Class != core.InboxClassAgentMessage || meta["relationship"] != core.AgentFamilySibling.String() {
			return row
		}
	}
	if len(batch) > 0 {
		row["details"].(map[string]any)["fromRelationship"] = core.AgentFamilySibling.String()
	}
	return row
}

func directInboxRow(text string, messages []core.InboxMessage) map[string]any {
	row := inboxArrivalRow(text, messages)
	row["details"].(map[string]any)["direct"] = true
	return row
}

// Direct batches contain the messages themselves. A preview only notifies
// the recipient and must leave the original available for inbox.read().
func directInboxDelivery(fields map[string]json.RawMessage) bool {
	if rawStringValue(fields["customType"]) != types.InboxNoticeCustomType {
		return false
	}
	var details struct {
		Class  string `json:"class"`
		Direct bool   `json:"direct"`
	}
	if json.Unmarshal(fields["details"], &details) != nil || details.Class != types.InboxNoticeClassArrival {
		return false
	}
	if details.Direct {
		return true
	}
	// Older transcripts have only the generated envelope, not the direct flag.
	text := rawStringValue(fields["content"])
	return strings.HasPrefix(text, "[inbox full] Delivering all ") || strings.HasPrefix(text, "[inbox high] Delivering ")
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
	return w.recordInboxQueue(journal, operation, busy, w.Core.steeringItems(), w.Core.followUpItems())
}

func (w *Worker) recordInboxQueue(journal *WorkerRecoveryJournal, operation string, busy bool, steering, followUp []QueuedItem) error {
	sessionID := ""
	var sessionFile *string
	if w.Core.Store != nil {
		sessionID = w.Core.Store.Header.ID
		sessionFile = &w.Core.Store.Path
	}
	return journal.RecordQueueState(w.Core.ActiveSessionID, sessionID, sessionFile, busy, operation, w.Core.QueuedInputSuspended)
}

func inboxStringPtr(value string) *string { return &value }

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
