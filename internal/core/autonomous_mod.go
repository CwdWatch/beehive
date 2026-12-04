package core

import (
	"time"
)

const (
	DefaultAutonomousContinuationPrompt        = "No human input is available in autonomous mode. Continue working until the host evaluator, verifier, or configured autonomous limits stop the run. If you were asking the user a question, make a reasonable assumption and verify it. If you believe you are blocked, prove it with host-observable evidence, preserve that evidence, and keep looking for safe progress while budget remains. Do not end the session yourself; the verifier/evaluator decides completion when configured gates pass."
	DefaultMaxContinuations             uint64 = 3
	DefaultMaxTurns                     uint64 = 12
	DefaultMaxTokens                    uint64 = 80000
	DefaultTimeoutMS                    uint64 = 1800000
	DefaultGateMaxRetries               uint64 = 3
	DefaultGateTimeoutMS                uint64 = 300000
	DefaultSubagentKeepAliveMS          uint64 = 1500000
	MaxSubagentKeepAliveMS              uint64 = 2147483647
	UnlimitedAutonomousLimit            uint64 = 9007199254740991
	AutonomousStatusCustomType                 = "autonomous_status"
)

type AgentAutonomousConfig struct {
	Enabled             *bool                      `json:"enabled,omitempty"`
	MaxContinuations    *uint64                    `json:"maxContinuations,omitempty"`
	MaxTurns            *uint64                    `json:"maxTurns,omitempty"`
	MaxTokens           *uint64                    `json:"maxTokens,omitempty"`
	TimeoutMS           *uint64                    `json:"timeoutMs,omitempty"`
	ContinuationPrompt  *string                    `json:"continuationPrompt,omitempty"`
	Gates               *AgentAutonomousGateConfig `json:"gates,omitempty"`
	SubagentKeepAliveMS *uint64                    `json:"subagentKeepAliveMs,omitempty"`
}
type AgentAutonomousGateConfig struct {
	Commands   []string `json:"commands,omitempty"`
	MaxRetries *uint64  `json:"maxRetries,omitempty"`
	TimeoutMS  *uint64  `json:"timeoutMs,omitempty"`
}
type AgentAutonomousGateFailure struct {
	Command  string `json:"command"`
	Attempt  uint64 `json:"attempt"`
	ExitText string `json:"exitText"`
	Output   string `json:"output"`
}
type AutonomousLimits struct {
	MaxContinuations uint64 `json:"maxContinuations"`
	MaxTurns         uint64 `json:"maxTurns"`
	MaxTokens        uint64 `json:"maxTokens"`
	TimeoutMS        uint64 `json:"timeoutMs"`
}
type NormalizedGateConfig struct {
	Commands   []string `json:"commands"`
	MaxRetries uint64   `json:"maxRetries"`
	TimeoutMS  uint64   `json:"timeoutMs"`
}
type GitWorktreeSnapshot struct {
	Status        string `json:"status"`
	Diff          string `json:"diff"`
	UntrackedHash string `json:"untrackedHash"`
}
type AutonomousRuntimeState struct {
	Enabled                                  bool
	ContinuationsUsed, TurnsUsed, TokensUsed uint64
	StartedAt                                *uint64
	Limits                                   AutonomousLimits
	ContinuationPrompt                       string
	Gates                                    NormalizedGateConfig
	GateAttempts                             map[string]uint64
	LastGateFailure                          *AgentAutonomousGateFailure
	LastGateFailureSnapshot                  *GitWorktreeSnapshot
	SubagentKeepAliveMS                      uint64
}
type AgentAutonomousStatus struct {
	Enabled             bool                        `json:"enabled"`
	ContinuationsUsed   uint64                      `json:"continuationsUsed"`
	TurnsUsed           uint64                      `json:"turnsUsed"`
	TokensUsed          uint64                      `json:"tokensUsed"`
	StartedAt           *uint64                     `json:"startedAt,omitempty"`
	Limits              AutonomousLimits            `json:"limits"`
	Gates               NormalizedGateConfig        `json:"gates"`
	GateAttempts        map[string]uint64           `json:"gateAttempts"`
	LastGateFailure     *AgentAutonomousGateFailure `json:"lastGateFailure,omitempty"`
	SubagentKeepAliveMS *uint64                     `json:"subagentKeepAliveMs,omitempty"`
}
type AutonomousLimitReason string

const (
	AutonomousMaxContinuations AutonomousLimitReason = "MaxContinuations"
	AutonomousMaxTurns         AutonomousLimitReason = "MaxTurns"
	AutonomousMaxTokens        AutonomousLimitReason = "MaxTokens"
	AutonomousTimeout          AutonomousLimitReason = "TimeoutMs"
)

func normalizeAutonomousLimit(v *uint64, fallback uint64) uint64 {
	if v == nil || *v == 0 {
		return fallback
	}
	return *v
}
func normalizeSubagentKeepAlive(v *uint64) uint64 {
	if v != nil && *v == 0 {
		return 0
	}
	n := normalizeAutonomousLimit(v, DefaultSubagentKeepAliveMS)
	if n > MaxSubagentKeepAliveMS {
		return MaxSubagentKeepAliveMS
	}
	return n
}
func nowMillis() uint64 { return uint64(time.Now().UnixMilli()) }
