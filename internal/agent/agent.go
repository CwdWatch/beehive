package agent

import (
	"sync"
)

type QueueMode uint8

const (
	QueueAll QueueMode = iota
	QueueOneAtATime
)

type AgentStateSnapshot struct {
	SystemPrompt     string
	Model            Model
	ThinkingLevel    ThinkingLevel
	Tools            []AgentTool
	Messages         []AgentMessage
	IsStreaming      bool
	StreamingMessage *AgentMessage
	PendingToolCalls map[string]struct{}
	ErrorMessage     *string
}
type AgentInitialState struct {
	SystemPrompt  *string
	Model         *Model
	ThinkingLevel *ThinkingLevel
	Tools         []AgentTool
	Messages      []AgentMessage
}
type Agent struct {
	mu                         sync.Mutex
	state                      AgentStateSnapshot
	steering, followUp         [][]AgentMessage
	steeringMode, followUpMode QueueMode
}

func NewAgent(initial AgentInitialState) *Agent {
	a := &Agent{state: AgentStateSnapshot{Model: UnknownModel(), ThinkingLevel: ThinkingMedium, PendingToolCalls: map[string]struct{}{}}}
	if initial.SystemPrompt != nil {
		a.state.SystemPrompt = *initial.SystemPrompt
	}
	if initial.Model != nil {
		a.state.Model = *initial.Model
	}
	if initial.ThinkingLevel != nil {
		a.state.ThinkingLevel = *initial.ThinkingLevel
	}
	a.state.Tools = append([]AgentTool(nil), initial.Tools...)
	a.state.Messages = append([]AgentMessage(nil), initial.Messages...)
	return a
}
func (a *Agent) State() AgentStateSnapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.state
	s.Tools = append([]AgentTool(nil), s.Tools...)
	s.Messages = append([]AgentMessage(nil), s.Messages...)
	return s
}
func (a *Agent) SetSystemPrompt(s string) { a.mu.Lock(); defer a.mu.Unlock(); a.state.SystemPrompt = s }
func (a *Agent) SetModel(m Model)         { a.mu.Lock(); defer a.mu.Unlock(); a.state.Model = m }
func (a *Agent) SetThinkingLevel(t ThinkingLevel) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.state.ThinkingLevel = t
}
func (a *Agent) SetTools(t []AgentTool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.state.Tools = append([]AgentTool(nil), t...)
}
func (a *Agent) SetMessages(m []AgentMessage) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.state.Messages = append([]AgentMessage(nil), m...)
}
func (a *Agent) AppendMessages(m []AgentMessage) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.state.Messages = append(a.state.Messages, m...)
}
func (a *Agent) Steer(messages []AgentMessage) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.steering = append(a.steering, append([]AgentMessage(nil), messages...))
}
func (a *Agent) FollowUp(messages []AgentMessage) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.followUp = append(a.followUp, append([]AgentMessage(nil), messages...))
}
func (a *Agent) ClearSteeringQueue() { a.mu.Lock(); defer a.mu.Unlock(); a.steering = nil }
func (a *Agent) ClearFollowUpQueue() { a.mu.Lock(); defer a.mu.Unlock(); a.followUp = nil }
func (a *Agent) PopSteering() ([]AgentMessage, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.steering) == 0 {
		return nil, false
	}
	m := a.steering[0]
	a.steering = a.steering[1:]
	return m, true
}
func (a *Agent) PopFollowUp() ([]AgentMessage, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.followUp) == 0 {
		return nil, false
	}
	m := a.followUp[0]
	a.followUp = a.followUp[1:]
	return m, true
}
func (a *Agent) HasQueuedMessages() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.steering) > 0 || len(a.followUp) > 0
}
