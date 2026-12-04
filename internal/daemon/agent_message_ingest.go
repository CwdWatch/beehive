package daemon

import "sync/atomic"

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
