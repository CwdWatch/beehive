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
		s.TurnsUsed++
		s.TokensUsed += input + output
	}
}
func (d ShellAutonomousDriver) AfterTurn(ctx context.Context, s *AutonomousRuntimeState, stopReason string) AutonomousFollowUp {
	if !s.Enabled || stopReason == "error" || stopReason == "aborted" {
		return AutonomousFollowUp{Kind: AutonomousInactive}
	}
	decision := ShouldAutonomouslyContinue(ctx, s, stopReason, d.Gates)
	if decision.ShouldContinue {
		s.ContinuationsUsed++
		text := AutonomousContinuationText(s)
		if decision.Reason == AutonomousDecisionGateFailed && s.LastGateFailure != nil {
			text = BuildAutonomousGateFailureContinuation(*s.LastGateFailure, s.Gates.MaxRetries, nowMillis())
		}
		return AutonomousFollowUp{Kind: AutonomousContinue, Text: text}
	}
	reason := string(AutonomousGatePassed)
	if decision.Reason == AutonomousDecisionLimitReached {
		reason = string(AutonomousGateRetryExhausted)
		if limit := autonomousLimitReached(s, nowMillis()); limit != "" {
			reason = string(limit)
		}
	}
	status := AutonomousStatus(s)
	return AutonomousFollowUp{Kind: AutonomousStop, Reason: reason, Status: &status}
}
func autonomousLimitReached(s *AutonomousRuntimeState, now uint64) AutonomousLimitReason {
	reason, _ := AutonomousLimitReasonForState(s, now)
	return reason
}
