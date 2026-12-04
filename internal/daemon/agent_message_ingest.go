package daemon

import (
	"errors"
	"sync/atomic"
)

const (
	DefaultAgentMessageMaxChars             = 16384
	DefaultAgentMessageMaxPendingPerSession = 20
	DefaultAgentMessageRateLimitCapacity    = 3
	DefaultAgentMessageRateLimitRefillMs    = uint64(1000)
)

type AgentMessageIngest struct{ paused atomic.Bool }

func NewAgentMessageIngest() *AgentMessageIngest    { return &AgentMessageIngest{} }
func (a *AgentMessageIngest) Paused() bool          { return a.paused.Load() }
func (a *AgentMessageIngest) SetPaused(paused bool) { a.paused.Store(paused) }
func (a *AgentMessageIngest) SafetyStatus() map[string]any {
	return map[string]any{"paused": a.Paused(), "maxMessageChars": DefaultAgentMessageMaxChars, "maxPendingPerSession": DefaultAgentMessageMaxPendingPerSession, "rateLimitCapacity": DefaultAgentMessageRateLimitCapacity, "rateLimitRefillMs": DefaultAgentMessageRateLimitRefillMs}
}
func (a *AgentMessageIngest) RefuseDelivery() error {
	if a.Paused() {
		return errors.New("Agent messaging is paused")
	}
	return nil
}

type AgentMessageInbox interface {
	WithdrawAgentMessages() []string
	RefreshWakeRows(*SessionCore)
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
