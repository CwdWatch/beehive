package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"

	"github.com/csmoke66/beehive/internal/core"
)

type AgentMessageIngest struct{ paused atomic.Bool }

func NewAgentMessageIngest() *AgentMessageIngest    { return &AgentMessageIngest{} }
func (a *AgentMessageIngest) Paused() bool          { return a.paused.Load() }
func (a *AgentMessageIngest) SetPaused(paused bool) { a.paused.Store(paused) }
func (a *AgentMessageIngest) SafetyStatus() map[string]any {
	return map[string]any{"paused": a.Paused(), "maxMessageChars": core.DefaultAgentMessageMaxChars, "maxPendingPerSession": core.DefaultAgentMessageMaxPendingPerSession, "rateLimitCapacity": core.DefaultAgentMessageRateLimitCapacity, "rateLimitRefillMs": core.DefaultAgentMessageRateLimitRefillMS}
}
func (a *AgentMessageIngest) RefuseDelivery() error {
	if a.Paused() {
		return errors.New("Agent messaging is paused")
	}
	return nil
}

type AgentMessageInbox interface {
	WithdrawAgentMessages() []string
	RefreshWakeRows(*SessionCore) bool
}

type workerAgentMessageInbox struct {
	engine *AgentSessionEngine
	inbox  *core.SessionInbox
}

func (i workerAgentMessageInbox) WithdrawAgentMessages() []string {
	withdrawn := i.inbox.WithdrawClass(core.InboxClassAgentMessage)
	if batch, live := i.engine.inboxArrivalBatch(i.inbox); live {
		kept := batch[:0]
		for _, message := range batch {
			if message.Class != core.InboxClassAgentMessage {
				kept = append(kept, message)
			}
		}
		i.engine.setInboxArrivalBatch(i.inbox, kept)
	}
	messages := make([]string, len(withdrawn))
	for index, message := range withdrawn {
		messages[index] = message.Text
	}
	return messages
}

func (i workerAgentMessageInbox) RefreshWakeRows(session *SessionCore) bool {
	waiting := i.inbox.WaitingMessages()
	batch, live := i.engine.inboxArrivalBatch(i.inbox)
	if !live {
		return false
	}
	waitingIDs := make(map[string]struct{}, len(waiting))
	for _, message := range waiting {
		waitingIDs[message.ID] = struct{}{}
	}
	recovered := len(batch) == 0
	arrivalQueued := false
	for _, lane := range [][]QueuedItem{session.steeringItems(), session.followUpItems()} {
		for _, item := range lane {
			if item.QueueKey != nil && *item.QueueKey == inboxArrivalQueueKey {
				arrivalQueued = true
			}
		}
	}
	filtered := make([]core.InboxMessage, 0, len(batch))
	for _, message := range batch {
		_, waiting := waitingIDs[message.ID]
		if waiting || arrivalQueued && message.Class == core.InboxClassAgentMessage {
			filtered = append(filtered, message)
		}
	}
	if recovered && len(waiting) > 0 {
		filtered = append(filtered, waiting...)
	}
	if !i.engine.setInboxArrivalBatch(i.inbox, filtered) {
		return false
	}
	changed := false
	if len(filtered) == 0 || allInboxMessagesLowPriority(filtered) {
		before := len(session.steeringItems()) + len(session.followUpItems())
		session.setQueue(LaneSteering, removeInboxRows(session.steeringItems(), inboxArrivalQueueKey))
		session.setQueue(LaneFollowUp, removeInboxRows(session.followUpItems(), inboxArrivalQueueKey))
		changed = changed || before != len(session.steeringItems())+len(session.followUpItems())
	} else {
		preview, text := core.ArrivalNotice(filtered, len(waiting))
		text = core.AppendInboxPriorityDetails(text, filtered)
		for _, lane := range []Lane{LaneSteering, LaneFollowUp} {
			items := session.queueItems(lane)
			for index := range items {
				item := &items[index]
				if item.QueueKey != nil && *item.QueueKey == inboxArrivalQueueKey {
					changed = rerenderInboxNotice(item, text) || changed
					if item.Preview == nil || *item.Preview != preview {
						item.Preview = inboxStringPtr(preview)
						changed = true
					}
				}
			}
			session.setQueue(lane, items)
		}
	}
	_, reminder, hasReminder := core.UnreadInboxReminder(waiting)
	if !hasReminder {
		before := len(session.steeringItems()) + len(session.followUpItems())
		session.setQueue(LaneSteering, removeInboxReminderRows(session.steeringItems()))
		session.setQueue(LaneFollowUp, removeInboxReminderRows(session.followUpItems()))
		return changed || before != len(session.steeringItems())+len(session.followUpItems())
	}
	for _, lane := range []Lane{LaneSteering, LaneFollowUp} {
		items := session.queueItems(lane)
		for index := range items {
			item := &items[index]
			if item.QueueKey != nil && *item.QueueKey == inboxReminderQueueKey {
				changed = rerenderInboxNotice(item, reminder) || changed
			}
		}
		session.setQueue(lane, items)
	}
	return changed
}

func allInboxMessagesLowPriority(messages []core.InboxMessage) bool {
	for _, message := range messages {
		if message.Priority() != core.InboxPriorityLow {
			return false
		}
	}
	return true
}

// ClearQueuedAgentMessages removes queued agent messages while preserving client prompts.
// The inbox withdraw and wake-row refresh happen before callers release the core admission lock.
func ClearQueuedAgentMessages(core *SessionCore, inbox AgentMessageInbox, inboxArrivalQueueKey string) map[string][]string {
	wakeFollowUp := false
	for _, item := range core.followUpItems() {
		if item.QueueKey != nil && *item.QueueKey == inboxArrivalQueueKey {
			wakeFollowUp = true
			break
		}
	}
	steering := make([]string, 0)
	followUp := make([]string, 0)
	retainedSteering := make([]QueuedItem, 0, len(core.steeringItems()))
	for _, item := range core.steeringItems() {
		if item.AgentMessage != nil {
			steering = append(steering, item.Message)
		} else {
			retainedSteering = append(retainedSteering, item)
		}
	}
	core.setQueue(LaneSteering, retainedSteering)
	retainedFollowUp := make([]QueuedItem, 0, len(core.followUpItems()))
	for _, item := range core.followUpItems() {
		if item.AgentMessage != nil {
			followUp = append(followUp, item.Message)
		} else {
			retainedFollowUp = append(retainedFollowUp, item)
		}
	}
	core.setQueue(LaneFollowUp, retainedFollowUp)
	if inbox != nil {
		withdrawn := inbox.WithdrawAgentMessages()
		if len(withdrawn) > 0 {
			inbox.RefreshWakeRows(core)
			if wakeFollowUp {
				followUp = append(followUp, withdrawn...)
			} else {
				steering = append(steering, withdrawn...)
			}
		}
	}
	return map[string][]string{"steering": steering, "followUp": followUp}
}
func (a *AgentMessageIngest) Pause(core *SessionCore, inbox AgentMessageInbox, key string) map[string][]string {
	a.SetPaused(true)
	return ClearQueuedAgentMessages(core, inbox, key)
}
func (a *AgentMessageIngest) Resume() { a.SetPaused(false) }
func (a *AgentMessageIngest) HandleStatus(created bool) DaemonResponse {
	if !created {
		return agentMessageIngestFailure("agent_messages_status")
	}
	return DaemonResponse{Type: "agent_messages_status", Success: true, Data: a.SafetyStatus()}
}
func (a *AgentMessageIngest) HandlePause(created bool, core *SessionCore, inbox AgentMessageInbox, key string) DaemonResponse {
	if !created {
		return agentMessageIngestFailure("agent_messages_pause")
	}
	a.Pause(core, inbox, key)
	return DaemonResponse{Type: "agent_messages_pause", Success: true, Data: a.SafetyStatus()}
}
func (a *AgentMessageIngest) HandleResume(created bool) DaemonResponse {
	if !created {
		return agentMessageIngestFailure("agent_messages_resume")
	}
	a.Resume()
	return DaemonResponse{Type: "agent_messages_resume", Success: true, Data: a.SafetyStatus()}
}
func (a *AgentMessageIngest) HandleClear(created bool, core *SessionCore, inbox AgentMessageInbox, key string) DaemonResponse {
	if !created {
		return agentMessageIngestFailure("agent_messages_clear")
	}
	return DaemonResponse{Type: "agent_messages_clear", Success: true, Data: ClearQueuedAgentMessages(core, inbox, key)}
}
func agentMessageIngestFailure(command string) DaemonResponse {
	message := command + " requires a created session"
	return DaemonResponse{Type: command, Success: false, Error: &message}
}
func (a *AgentMessageIngest) RefuseDeliveryResponse() *DaemonResponse {
	if a.Paused() {
		message := "Agent messaging is paused"
		return &DaemonResponse{Type: "worker_deliver_message", Success: false, Error: &message}
	}
	return nil
}

func (w *Worker) agentMessageInbox() AgentMessageInbox {
	engine, ok := w.Engine.(*AgentSessionEngine)
	if !ok {
		return nil
	}
	inbox := engine.Inbox()
	if inbox == nil {
		return nil
	}
	return workerAgentMessageInbox{engine: engine, inbox: inbox}
}

func (w *Worker) HandleAgentMessagesStatus() DaemonResponse {
	const command = "agent_messages_status"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	return w.agentMessages.HandleStatus(true)
}

// withdrawAgentInputsLocked requires recoveryMu and the session loop.
func (w *Worker) withdrawAgentInputsLocked() error {
	if w.mailbox == nil {
		return nil
	}
	var ids []string
	for _, input := range w.mailbox.Pending() {
		if input.Kind == "inbox" {
			var saved mailboxInboxNotice
			if err := json.Unmarshal(input.Message, &saved); err != nil {
				return err
			}
			if saved.Notice.Class == core.InboxClassAgentMessage {
				ids = append(ids, input.ID)
			}
			continue
		}
		if input.Kind == "queue" {
			var record WorkerQueueItemRecord
			if err := json.Unmarshal(input.Message, &record); err != nil {
				return err
			}
			if queueItemFromRecord(record).AgentMessage != nil {
				ids = append(ids, input.ID)
			}
		}
	}
	return w.mailbox.WithdrawMany(ids)
}

func (w *Worker) withdrawAgentMessages(pause bool) (map[string][]string, bool, error) {
	generation := w.replacementGeneration.Load()
	w.recoveryMu.Lock()
	if err := w.checkEngineAdmissionGeneration(generation); err != nil {
		w.recoveryMu.Unlock()
		return nil, false, err
	}
	loop, release := w.acquireSessionLoop()
	var data map[string][]string
	var hasWork bool
	err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return errors.New("session core is unavailable")
		}
		if err := w.checkEngineAdmissionGeneration(generation); err != nil {
			return err
		}
		if err := w.withdrawAgentInputsLocked(); err != nil {
			return err
		}
		inbox := w.agentMessageInbox()
		if pause {
			data = w.agentMessages.Pause(session, inbox, inboxArrivalQueueKey)
		} else {
			data = ClearQueuedAgentMessages(session, inbox, inboxArrivalQueueKey)
		}
		hasWork = len(session.steeringItems()) > 0 || len(session.followUpItems()) > 0
		close(w.stateChanged)
		w.stateChanged = make(chan struct{})
		return nil
	})
	release()
	w.recoveryMu.Unlock()
	return data, hasWork, err
}

func (w *Worker) HandleAgentMessagesPause() DaemonResponse {
	const command = "agent_messages_pause"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	_, hasWork, err := w.withdrawAgentMessages(true)
	if err != nil {
		return responseFailure(nil, command, "Could not persist agent-message withdrawal: "+err.Error(), nil)
	}
	checkpointErr := w.checkpointQueueRecovery(QueueCheckpoint{Operation: "queue_purged"})
	if hasWork {
		select {
		case w.Work <- struct{}{}:
		default:
		}
	}
	if checkpointErr != nil {
		return responseFailure(nil, command, "Could not persist cleared agent messages: "+checkpointErr.Error(), nil)
	}
	return DaemonResponse{Type: command, Success: true, Data: w.agentMessages.SafetyStatus()}
}

func (w *Worker) HandleAgentMessagesResume() DaemonResponse {
	const command = "agent_messages_resume"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	return w.agentMessages.HandleResume(true)
}

func (w *Worker) HandleAgentMessagesClear() DaemonResponse {
	const command = "agent_messages_clear"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	data, hasWork, err := w.withdrawAgentMessages(false)
	if err != nil {
		return responseFailure(nil, command, "Could not persist agent-message withdrawal: "+err.Error(), nil)
	}
	checkpointErr := w.checkpointQueueRecovery(QueueCheckpoint{Operation: "queue_purged"})
	if hasWork {
		select {
		case w.Work <- struct{}{}:
		default:
		}
	}
	if checkpointErr != nil {
		return responseFailure(nil, command, "Could not persist cleared agent messages: "+checkpointErr.Error(), nil)
	}
	return DaemonResponse{Type: command, Success: true, Data: data}
}
