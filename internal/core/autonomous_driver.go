package core

import "context"

type AutonomousFollowUpKind string

const (
	AutonomousInactive AutonomousFollowUpKind = "inactive"
	AutonomousContinue AutonomousFollowUpKind = "continue"
	AutonomousStop     AutonomousFollowUpKind = "stop"
)

type AutonomousFollowUp struct {
	Kind   AutonomousFollowUpKind
	Text   string
	Reason string
	Status *AgentAutonomousStatus
}
type AutonomousStopReason string

const (
	AutonomousGatePassed         AutonomousStopReason = "gate_passed"
	AutonomousGateRetryExhausted AutonomousStopReason = "gate_retry_exhausted"
)

type AutonomousDriver interface {
	AccountMessage(state *AutonomousRuntimeState, inputTokens, outputTokens uint64, errored bool)
	AfterTurn(ctx context.Context, state *AutonomousRuntimeState, stopReason string) AutonomousFollowUp
}
type ShellAutonomousDriver struct{ Gates ShellGateRunner }

func NewShellAutonomousDriver(cwd string) ShellAutonomousDriver {
	return ShellAutonomousDriver{Gates: NewShellGateRunner(cwd)}
}
func (d ShellAutonomousDriver) AccountMessage(s *AutonomousRuntimeState, input, output uint64, errored bool) {
	if s.Enabled && !errored {
		s.TokensUsed += input + output
	}
}
func (d ShellAutonomousDriver) AfterTurn(ctx context.Context, s *AutonomousRuntimeState, stopReason string) AutonomousFollowUp {
	if !s.Enabled || stopReason == "error" || stopReason == "aborted" {
		return AutonomousFollowUp{Kind: AutonomousInactive}
	}
	s.TurnsUsed++
	if len(s.Gates.Commands) > 0 {
		allPassed := true
		for _, command := range s.Gates.Commands {
			attempt := s.GateAttempts[command] + 1
			s.GateAttempts[command] = attempt
			r := d.Gates.RunGate(ctx, command, s.Gates.TimeoutMS)
			if r.Status == nil || *r.Status != 0 {
				allPassed = false
				if attempt >= s.Gates.MaxRetries {
					return AutonomousFollowUp{Kind: AutonomousStop, Reason: string(AutonomousGateRetryExhausted), Status: statusFromRuntime(s)}
				}
				break
			}
		}
		if allPassed {
			return AutonomousFollowUp{Kind: AutonomousStop, Reason: string(AutonomousGatePassed), Status: statusFromRuntime(s)}
		}
	}
	if limit := AutonomousLimitReached(s, nowMillis()); limit != "" {
		return AutonomousFollowUp{Kind: AutonomousStop, Reason: string(limit), Status: statusFromRuntime(s)}
	}
	s.ContinuationsUsed++
	return AutonomousFollowUp{Kind: AutonomousContinue, Text: s.ContinuationPrompt}
}
func statusFromRuntime(s *AutonomousRuntimeState) *AgentAutonomousStatus {
	return &AgentAutonomousStatus{Enabled: s.Enabled, ContinuationsUsed: s.ContinuationsUsed, TurnsUsed: s.TurnsUsed, TokensUsed: s.TokensUsed, StartedAt: s.StartedAt, Limits: s.Limits, Gates: s.Gates, GateAttempts: s.GateAttempts, LastGateFailure: s.LastGateFailure, SubagentKeepAliveMS: &s.SubagentKeepAliveMS}
}
func AutonomousLimitReached(s *AutonomousRuntimeState, now uint64) AutonomousLimitReason {
	if s.ContinuationsUsed >= s.Limits.MaxContinuations {
		return AutonomousMaxContinuations
	}
	if s.TurnsUsed >= s.Limits.MaxTurns {
		return AutonomousMaxTurns
	}
	if s.TokensUsed >= s.Limits.MaxTokens {
		return AutonomousMaxTokens
	}
	if s.StartedAt != nil && now-*s.StartedAt >= s.Limits.TimeoutMS {
		return AutonomousTimeout
	}
	return ""
}
