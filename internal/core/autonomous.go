package core

import (
	"fmt"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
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
func CreateAutonomousRuntimeState(config, defaults *AgentAutonomousConfig) AutonomousRuntimeState {
	if defaults == nil {
		defaults = &AgentAutonomousConfig{}
	}
	enabled := config != nil && config.Enabled != nil && *config.Enabled
	get := func(v, d *uint64, fallback uint64) uint64 {
		if d != nil {
			fallback = normalizeAutonomousLimit(d, fallback)
		}
		if config != nil {
			return normalizeAutonomousLimit(v, fallback)
		}
		return fallback
	}
	s := AutonomousRuntimeState{Enabled: enabled, Limits: AutonomousLimits{get(nil, defaults.MaxContinuations, DefaultMaxContinuations), get(nil, defaults.MaxTurns, DefaultMaxTurns), get(nil, defaults.MaxTokens, DefaultMaxTokens), get(nil, defaults.TimeoutMS, DefaultTimeoutMS)}, ContinuationPrompt: DefaultAutonomousContinuationPrompt, Gates: NormalizedGateConfig{Commands: []string{}, MaxRetries: DefaultGateMaxRetries, TimeoutMS: DefaultGateTimeoutMS}, GateAttempts: map[string]uint64{}, SubagentKeepAliveMS: normalizeSubagentKeepAlive(nil)}
	if config != nil {
		s.Limits = AutonomousLimits{get(config.MaxContinuations, defaults.MaxContinuations, DefaultMaxContinuations), get(config.MaxTurns, defaults.MaxTurns, DefaultMaxTurns), get(config.MaxTokens, defaults.MaxTokens, DefaultMaxTokens), get(config.TimeoutMS, defaults.TimeoutMS, DefaultTimeoutMS)}
		if config.ContinuationPrompt != nil && strings.TrimSpace(*config.ContinuationPrompt) != "" {
			s.ContinuationPrompt = strings.TrimSpace(*config.ContinuationPrompt)
		}
		if config.Gates != nil {
			commands := append([]string{}, config.Gates.Commands...)
			s.Gates = NormalizedGateConfig{Commands: commands, MaxRetries: normalizeAutonomousLimit(config.Gates.MaxRetries, DefaultGateMaxRetries), TimeoutMS: normalizeAutonomousLimit(config.Gates.TimeoutMS, DefaultGateTimeoutMS)}
		}
		s.SubagentKeepAliveMS = normalizeSubagentKeepAlive(config.SubagentKeepAliveMS)
		if enabled {
			n := nowMillis()
			s.StartedAt = &n
		}
	}
	return s
}
func SetAutonomousEnabled(s *AutonomousRuntimeState, enabled bool) {
	s.Enabled = enabled
	s.GateAttempts = map[string]uint64{}
	s.LastGateFailure = nil
	s.LastGateFailureSnapshot = nil
	if enabled {
		s.ContinuationsUsed = 0
		s.TurnsUsed = 0
		s.TokensUsed = 0
		n := nowMillis()
		s.StartedAt = &n
	} else {
		s.StartedAt = nil
	}
}
func SetAutonomousLimits(s *AutonomousRuntimeState, c AgentAutonomousConfig) {
	s.Limits.MaxContinuations = normalizeAutonomousLimit(c.MaxContinuations, s.Limits.MaxContinuations)
	s.Limits.MaxTurns = normalizeAutonomousLimit(c.MaxTurns, s.Limits.MaxTurns)
	s.Limits.MaxTokens = normalizeAutonomousLimit(c.MaxTokens, s.Limits.MaxTokens)
	s.Limits.TimeoutMS = normalizeAutonomousLimit(c.TimeoutMS, s.Limits.TimeoutMS)
	if c.ContinuationPrompt != nil && strings.TrimSpace(*c.ContinuationPrompt) != "" {
		s.ContinuationPrompt = strings.TrimSpace(*c.ContinuationPrompt)
	}
	if c.Gates != nil {
		if c.Gates.Commands != nil {
			s.Gates.Commands = append([]string{}, c.Gates.Commands...)
		}
		s.Gates.MaxRetries = normalizeAutonomousLimit(c.Gates.MaxRetries, s.Gates.MaxRetries)
		s.Gates.TimeoutMS = normalizeAutonomousLimit(c.Gates.TimeoutMS, s.Gates.TimeoutMS)
	}
	if c.SubagentKeepAliveMS != nil {
		s.SubagentKeepAliveMS = normalizeSubagentKeepAlive(c.SubagentKeepAliveMS)
	}
}
func AutonomousStatus(s *AutonomousRuntimeState) AgentAutonomousStatus {
	status := AgentAutonomousStatus{Enabled: s.Enabled, ContinuationsUsed: s.ContinuationsUsed, TurnsUsed: s.TurnsUsed, TokensUsed: s.TokensUsed, Limits: s.Limits, Gates: s.Gates, GateAttempts: make(map[string]uint64, len(s.GateAttempts)), SubagentKeepAliveMS: new(uint64)}
	status.Gates.Commands = append([]string{}, s.Gates.Commands...)
	*status.SubagentKeepAliveMS = s.SubagentKeepAliveMS
	if s.StartedAt != nil {
		started := *s.StartedAt
		status.StartedAt = &started
	}
	for command, attempt := range s.GateAttempts {
		status.GateAttempts[command] = attempt
	}
	if s.LastGateFailure != nil {
		failure := *s.LastGateFailure
		status.LastGateFailure = &failure
	}
	return status
}

// AddAutonomousUsage accounts input, output, and cache-write tokens; cache reads are repeated context.
func AddAutonomousUsage(s *AutonomousRuntimeState, usage *types.Usage) {
	if !s.Enabled {
		return
	}
	s.TurnsUsed++
	s.TokensUsed += AutonomousTokenDelta(usage)
}

func AddAutonomousContinuation(s *AutonomousRuntimeState) {
	if s.Enabled {
		s.ContinuationsUsed++
	}
}

func AutonomousTokenDelta(usage *types.Usage) uint64 {
	if usage == nil {
		return 0
	}
	return usage.Input + usage.Output + usage.CacheWrite
}

func DisabledAutonomousStatus() AgentAutonomousStatus {
	state := CreateAutonomousRuntimeState(nil, nil)
	return AutonomousStatus(&state)
}

func AutonomousLimitReasonOfStatus(status AgentAutonomousStatus, now uint64) (AutonomousLimitReason, bool) {
	return autonomousLimitReasonFor(status.ContinuationsUsed, status.TurnsUsed, status.TokensUsed, status.StartedAt, status.Limits, now)
}

func AutonomousLimitReasonForState(state *AutonomousRuntimeState, now uint64) (AutonomousLimitReason, bool) {
	return autonomousLimitReasonFor(state.ContinuationsUsed, state.TurnsUsed, state.TokensUsed, state.StartedAt, state.Limits, now)
}

func autonomousLimitReasonFor(continuations, turns, tokens uint64, started *uint64, limits AutonomousLimits, now uint64) (AutonomousLimitReason, bool) {
	switch {
	case continuations >= limits.MaxContinuations:
		return AutonomousMaxContinuations, true
	case turns >= limits.MaxTurns:
		return AutonomousMaxTurns, true
	case tokens >= limits.MaxTokens:
		return AutonomousMaxTokens, true
	case started != nil && now >= *started && now-*started >= limits.TimeoutMS:
		return AutonomousTimeout, true
	default:
		return "", false
	}
}

func BuildAutonomousGateFailureContinuation(failure AgentAutonomousGateFailure, maxRetries, timestamp uint64) string {
	output := ""
	if failure.Output != "" {
		output = "\nOutput:\n" + failure.Output + "\n"
	}
	return "[autonomous-continuation: gate-failed]\n\nAutonomous quality gate failed (attempt " + fmt.Sprint(failure.Attempt) + "/" + fmt.Sprint(maxRetries) + "): `" + failure.Command + "` " + failure.ExitText + ".\n" + output + "\nContinue working. Fix the failure, then produce terminal evidence. Timestamp: " + FormatISO(int64(timestamp)) + "."
}

func AutonomousContinuationText(state *AutonomousRuntimeState) string {
	return "[autonomous-continuation]\n\n" + state.ContinuationPrompt
}

func AutonomousContinuationLoopRow(text string, timestamp uint64) agent.AgentMessage {
	row := agent.User(text)
	row.Timestamp = int64(timestamp)
	if row.User != nil {
		row.User.Timestamp = int64(timestamp)
	}
	return row
}

func LatestAutonomousGateAttempt(status AgentAutonomousStatus) uint64 {
	latest := uint64(0)
	if status.LastGateFailure != nil {
		latest = status.LastGateFailure.Attempt
	}
	for _, attempt := range status.GateAttempts {
		if attempt > latest {
			latest = attempt
		}
	}
	return latest
}

func DescribeAutonomousLimit(status AgentAutonomousStatus, reason AutonomousLimitReason, now uint64) string {
	switch reason {
	case AutonomousMaxContinuations:
		return fmt.Sprintf("maxContinuations reached (%d/%d)", status.ContinuationsUsed, status.Limits.MaxContinuations)
	case AutonomousMaxTurns:
		return fmt.Sprintf("maxTurns reached (%d/%d)", status.TurnsUsed, status.Limits.MaxTurns)
	case AutonomousMaxTokens:
		return fmt.Sprintf("maxTokens reached (%d/%d)", status.TokensUsed, status.Limits.MaxTokens)
	case AutonomousTimeout:
		elapsed := uint64(0)
		if status.StartedAt != nil && now >= *status.StartedAt {
			elapsed = now - *status.StartedAt
		}
		return fmt.Sprintf("timeoutMs reached (%d/%d)", elapsed, status.Limits.TimeoutMS)
	default:
		return ""
	}
}

type AutonomousGateResult string

const (
	AutonomousGatePassed         AutonomousGateResult = "passed"
	AutonomousGateFailed         AutonomousGateResult = "failed"
	AutonomousGateRetryExhausted AutonomousGateResult = "retry_exhausted"
)

type AutonomousDecisionReason string

const (
	AutonomousMissingTerminalEvidence AutonomousDecisionReason = "missing_terminal_evidence"
	AutonomousDecisionGateFailed      AutonomousDecisionReason = "gate_failed"
	AutonomousNotNeeded               AutonomousDecisionReason = "not_needed"
	AutonomousDecisionLimitReached    AutonomousDecisionReason = "limit_reached"
)

type AutonomousDecision struct {
	ShouldContinue bool
	Reason         AutonomousDecisionReason
}
