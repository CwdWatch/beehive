package daemon

import (
	"errors"
	"sync/atomic"
)

const (
	DefaultAgentMessageMaxChars             = 16384
	DefaultAgentMessageMaxPendingPerSession = 20
	DefaultAgentMessageRateLimitCapacity    = 3
	DefaultAgentMessageRateLimitRefillMs    = 1000
)

// AgentMessageIngest owns the worker's pause gate for agent-message delivery.
type AgentMessageIngest struct{ paused atomic.Bool }

func NewAgentMessageIngest() *AgentMessageIngest    { return &AgentMessageIngest{} }
func (a *AgentMessageIngest) Paused() bool          { return a.paused.Load() }
func (a *AgentMessageIngest) SetPaused(paused bool) { a.paused.Store(paused) }

// SafetyStatus returns the stable agent_messages_status data fields.
func (a *AgentMessageIngest) SafetyStatus() map[string]any {
	return map[string]any{"paused": a.Paused(), "maxMessageChars": DefaultAgentMessageMaxChars, "maxPendingPerSession": DefaultAgentMessageMaxPendingPerSession, "rateLimitCapacity": DefaultAgentMessageRateLimitCapacity, "rateLimitRefillMs": DefaultAgentMessageRateLimitRefillMs}
}

// AgentMessageQueueItem is one prompt in a worker lane; client prompts have AgentMessage=false.
type AgentMessageQueueItem struct {
	Message      string
	AgentMessage bool
	QueueKey     *string
}
type AgentMessageQueue struct {
	Steering []AgentMessageQueueItem
	FollowUp []AgentMessageQueueItem
}
type AgentMessageInbox interface {
	WithdrawAgentMessages() []string
	RefreshWakeRows(*AgentMessageQueue)
}

// ClearQueuedAgentMessages removes agent-originated prompts but retains client prompts. Inbox
// withdrawals are routed to the lane holding the shared wake row, defaulting to steering.
func ClearQueuedAgentMessages(queue *AgentMessageQueue, inbox AgentMessageInbox, inboxArrivalQueueKey string) map[string][]string {
	wakeFollowUp := false
	for _, item := range queue.FollowUp {
		if item.QueueKey != nil && *item.QueueKey == inboxArrivalQueueKey {
			wakeFollowUp = true
			break
		}
	}
	var steering, followUp []string
	var keepSteering, keepFollowUp []AgentMessageQueueItem
	for _, item := range queue.Steering {
		if item.AgentMessage {
			steering = append(steering, item.Message)
		} else {
			keepSteering = append(keepSteering, item)
		}
	}
	for _, item := range queue.FollowUp {
		if item.AgentMessage {
			followUp = append(followUp, item.Message)
		} else {
			keepFollowUp = append(keepFollowUp, item)
		}
	}
	queue.Steering, queue.FollowUp = keepSteering, keepFollowUp
	if inbox != nil {
		withdrawn := inbox.WithdrawAgentMessages()
		if len(withdrawn) > 0 {
			inbox.RefreshWakeRows(queue)
			if wakeFollowUp {
				followUp = append(followUp, withdrawn...)
			} else {
				steering = append(steering, withdrawn...)
			}
		}
	}
	return map[string][]string{"steering": steering, "followUp": followUp}
}

// Pause switches off delivery before clearing all queued agent prompts.
func (a *AgentMessageIngest) Pause(queue *AgentMessageQueue, inbox AgentMessageInbox, key string) map[string][]string {
	a.SetPaused(true)
	return ClearQueuedAgentMessages(queue, inbox, key)
}
func (a *AgentMessageIngest) Resume() { a.SetPaused(false) }

// RefuseDelivery returns the stable worker-delivery pause error.
func (a *AgentMessageIngest) RefuseDelivery() error {
	if a.Paused() {
		return errors.New("Agent messaging is paused")
	}
	return nil
}
