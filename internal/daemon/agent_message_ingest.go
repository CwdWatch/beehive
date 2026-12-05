package daemon

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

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
	filtered := make([]core.InboxMessage, 0, len(batch))
	for _, message := range batch {
		if _, waiting := waitingIDs[message.ID]; waiting {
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
		before := len(session.Steering) + len(session.FollowUp)
		session.Steering = removeInboxRows(session.Steering, inboxArrivalQueueKey)
		session.FollowUp = removeInboxRows(session.FollowUp, inboxArrivalQueueKey)
		changed = changed || before != len(session.Steering)+len(session.FollowUp)
	} else {
		preview, text := inboxArrivalNotice(filtered, len(waiting))
		text = i.inbox.WithPersistenceErrorClause(text)
		for _, lane := range []*[]QueuedItem{&session.Steering, &session.FollowUp} {
			for index := range *lane {
				item := &(*lane)[index]
				if item.QueueKey != nil && *item.QueueKey == inboxArrivalQueueKey {
					changed = rerenderInboxNotice(item, text) || changed
					if item.Preview == nil || *item.Preview != preview {
						item.Preview = inboxStringPtr(preview)
						changed = true
					}
				}
			}
		}
	}
	_, reminder, hasReminder := core.UnreadInboxReminder(waiting)
	if !hasReminder {
		before := len(session.Steering) + len(session.FollowUp)
		session.Steering = removeInboxReminderRows(session.Steering)
		session.FollowUp = removeInboxReminderRows(session.FollowUp)
		return changed || before != len(session.Steering)+len(session.FollowUp)
	}
	reminder = i.inbox.WithPersistenceErrorClause(reminder)
	for _, lane := range []*[]QueuedItem{&session.Steering, &session.FollowUp} {
		for index := range *lane {
			item := &(*lane)[index]
			if item.QueueKey != nil && *item.QueueKey == inboxReminderQueueKey {
				changed = rerenderInboxNotice(item, reminder) || changed
			}
		}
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

func inboxArrivalNotice(batch []core.InboxMessage, totalWaiting int) (string, string) {
	last := batch[len(batch)-1]
	classes := make([]string, 0, len(batch))
	counts := make(map[string]int, len(batch))
	for _, message := range batch {
		if _, ok := counts[message.Class]; !ok {
			classes = append(classes, message.Class)
		}
		counts[message.Class]++
	}
	count := len(batch)
	summary := ""
	switch {
	case count == 1:
		summary = fmt.Sprintf("1 new message (%s)", last.Class)
	case len(classes) == 1:
		summary = fmt.Sprintf("%d new %s messages", count, classes[0])
	default:
		breakdown := make([]string, len(classes))
		for index, class := range classes {
			breakdown[index] = fmt.Sprintf("%d %s", counts[class], class)
		}
		summary = fmt.Sprintf("%d new messages (%s)", count, strings.Join(breakdown, ", "))
	}
	windowStart := time.UnixMilli(int64(batch[0].ArrivedAtMS)).UTC().Format("15:04")
	windowEnd := time.UnixMilli(int64(last.ArrivedAtMS)).UTC().Format("15:04")
	window := windowEnd
	if count > 1 {
		window = windowStart + "-" + windowEnd
	}
	preview := "Inbox: " + summary
	var text strings.Builder
	fmt.Fprintf(&text, "[inbox %s UTC] %s; %d unread. rlm.inbox.read()", window, summary, totalWaiting)
	shownMedium, omittedMedium := 0, 0
	for _, message := range batch {
		limit := -1
		switch message.Priority() {
		case core.InboxPriorityMedium:
			if shownMedium >= 5 {
				omittedMedium++
				continue
			}
			shownMedium++
			limit = 200
		case core.InboxPriorityHigh:
		default:
			continue
		}
		text.WriteString("\n • ")
		sender := message.Class
		if message.Sender != nil {
			sender = *message.Sender
		}
		appendInboxField(&text, sender, 64)
		text.WriteString(": ")
		appendInboxField(&text, message.Text, limit)
	}
	if omittedMedium > 0 {
		fmt.Fprintf(&text, "\n … %d more medium-priority unread", omittedMedium)
	}
	return preview, text.String()
}

func appendInboxField(out *strings.Builder, value string, limit int) {
	index := 0
	for _, character := range value {
		if index == limit {
			out.WriteRune('…')
			break
		}
		index++
		if unicode.IsControl(character) || character >= '‪' && character <= '‮' || character >= '⁦' && character <= '⁩' {
			quoted := strconv.QuoteRune(character)
			out.WriteString(quoted[1 : len(quoted)-1])
		} else {
			out.WriteRune(character)
		}
	}
}

// ClearQueuedAgentMessages removes queued agent messages while preserving client prompts.
// The inbox withdraw and wake-row refresh happen before callers release the core admission lock.
func ClearQueuedAgentMessages(core *SessionCore, inbox AgentMessageInbox, inboxArrivalQueueKey string) map[string][]string {
	wakeFollowUp := false
	for _, item := range core.FollowUp {
		if item.QueueKey != nil && *item.QueueKey == inboxArrivalQueueKey {
			wakeFollowUp = true
			break
		}
	}
	steering := make([]string, 0)
	followUp := make([]string, 0)
	retainedSteering := make([]QueuedItem, 0, len(core.Steering))
	for _, item := range core.Steering {
		if item.AgentMessage != nil {
			steering = append(steering, item.Message)
		} else {
			retainedSteering = append(retainedSteering, item)
		}
	}
	core.Steering = retainedSteering
	retainedFollowUp := make([]QueuedItem, 0, len(core.FollowUp))
	for _, item := range core.FollowUp {
		if item.AgentMessage != nil {
			followUp = append(followUp, item.Message)
		} else {
			retainedFollowUp = append(retainedFollowUp, item)
		}
	}
	core.FollowUp = retainedFollowUp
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

func (w *Worker) HandleAgentMessagesPause() DaemonResponse {
	const command = "agent_messages_pause"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	inbox := w.agentMessageInbox()
	w.Mu.Lock()
	w.agentMessages.Pause(w.Core, inbox, inboxArrivalQueueKey)
	hasWork := len(w.Core.Steering) > 0 || len(w.Core.FollowUp) > 0
	w.Mu.Unlock()
	w.signalStateChanged()
	if hasWork {
		select {
		case w.Work <- struct{}{}:
		default:
		}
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
	inbox := w.agentMessageInbox()
	w.Mu.Lock()
	data := ClearQueuedAgentMessages(w.Core, inbox, inboxArrivalQueueKey)
	hasWork := len(w.Core.Steering) > 0 || len(w.Core.FollowUp) > 0
	w.Mu.Unlock()
	w.signalStateChanged()
	if hasWork {
		select {
		case w.Work <- struct{}{}:
		default:
		}
	}
	return DaemonResponse{Type: command, Success: true, Data: data}
}
