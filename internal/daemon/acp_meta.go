package daemon

import (
	"encoding/json"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

const BeehiveMetaNamespace = "ai.beehive"

type BeehiveCwdMeta struct {
	Requested string `json:"requested"`
	Actual    string `json:"actual"`
}
type BeehiveQuiescenceMeta struct {
	OutstandingSubagents             uint64 `json:"outstandingSubagents"`
	RemainingAutonomousContinuations uint64 `json:"remainingAutonomousContinuations"`
	OutstandingBackgroundJobs        uint64 `json:"outstandingBackgroundJobs"`
}
type BeehiveEventPhase string

const (
	BeehiveEvent              BeehiveEventPhase = "event"
	BeehiveResponseBoundary   BeehiveEventPhase = "responseBoundary"
	BeehiveTerminalQuiescence BeehiveEventPhase = "terminalQuiescence"
)

type BeehiveOutcome string

const (
	BeehiveResult BeehiveOutcome = "result"
	BeehiveError  BeehiveOutcome = "error"
)

type BeehiveSessionMeta struct {
	PromptTurnID               *uint64                  `json:"promptTurnId,omitempty"`
	EventSequence              *uint64                  `json:"eventSequence,omitempty"`
	Phase                      *BeehiveEventPhase       `json:"phase,omitempty"`
	Outcome                    *BeehiveOutcome          `json:"outcome,omitempty"`
	TerminalQuiescenceExpected *bool                    `json:"terminalQuiescenceExpected,omitempty"`
	CWD                        *BeehiveCwdMeta          `json:"cwd,omitempty"`
	Quiescence                 *BeehiveQuiescenceMeta   `json:"quiescence,omitempty"`
	Ipython                    any                      `json:"ipython,omitempty"`
	HeartbeatsChanged          *bool                    `json:"heartbeatsChanged,omitempty"`
	Goal                       *BeehiveGoalMeta         `json:"goal,omitempty"`
	Refinement                 *BeehiveRefinementMeta   `json:"refinement,omitempty"`
	AgentMessage               *BeehiveAgentMessageMeta `json:"agentMessage,omitempty"`
	Compaction                 *BeehiveCompactionMeta   `json:"compaction,omitempty"`
	Subagents                  *[]BeehiveSubagentMeta   `json:"subagents,omitempty"`
	Autonomous                 *BeehiveAutonomousMeta   `json:"autonomous,omitempty"`
}
type BeehiveGoalMeta struct {
	Status      string  `json:"status"`
	Objective   *string `json:"objective,omitempty"`
	TokenBudget *uint64 `json:"tokenBudget,omitempty"`
	TokensUsed  *uint64 `json:"tokensUsed,omitempty"`
}
type BeehiveRefinementMeta struct {
	Status  string    `json:"status"`
	Summary *string   `json:"summary,omitempty"`
	Changes *[]string `json:"changes,omitempty"`
	Error   *string   `json:"error,omitempty"`
}
type BeehiveAgentMessageMeta struct {
	ToolCallID     string  `json:"toolCallId"`
	Target         *string `json:"target,omitempty"`
	DeliveryStatus *string `json:"deliveryStatus,omitempty"`
}
type BeehiveCompactionMeta struct {
	TokensBefore *uint64 `json:"tokensBefore,omitempty"`
	Summary      *string `json:"summary,omitempty"`
}
type BeehiveSubagentMeta struct {
	ID          string  `json:"id"`
	SessionName *string `json:"sessionName,omitempty"`
	Status      string  `json:"status"`
	Model       *string `json:"model,omitempty"`
	Depth       *uint64 `json:"depth,omitempty"`
	TokenCount  *uint64 `json:"tokenCount,omitempty"`
	Error       *string `json:"error,omitempty"`
}

// AutonomousMeta maps daemon run accounting and the most recent gate failure.
func AutonomousMeta(status *core.AgentAutonomousStatus) BeehiveAutonomousMeta {
	var gate uint64
	for _, attempt := range status.GateAttempts {
		if attempt > gate {
			gate = attempt
		}
	}
	if status.LastGateFailure != nil && status.LastGateFailure.Attempt > gate {
		gate = status.LastGateFailure.Attempt
	}
	result := BeehiveAutonomousMeta{Enabled: status.Enabled, ContinuationsUsed: status.ContinuationsUsed, TurnsUsed: status.TurnsUsed, TokensUsed: status.TokensUsed}
	if gate > 0 {
		result.GateAttempt = &gate
	}
	if status.LastGateFailure != nil {
		failure := status.LastGateFailure.ExitText
		result.GateFailure = &failure
	}
	return result
}
func autonomousLimitReason(status *core.AgentAutonomousStatus, now uint64) string {
	if status.Limits.MaxTokens > 0 && status.TokensUsed >= status.Limits.MaxTokens {
		return "MaxTokens"
	}
	if status.Limits.MaxContinuations > 0 && status.ContinuationsUsed >= status.Limits.MaxContinuations {
		return "MaxContinuations"
	}
	if status.Limits.MaxTurns > 0 && status.TurnsUsed >= status.Limits.MaxTurns {
		return "MaxTurns"
	}
	if status.StartedAt != nil && status.Limits.TimeoutMS > 0 && now >= *status.StartedAt && now-*status.StartedAt >= status.Limits.TimeoutMS {
		return "TimeoutMs"
	}
	return ""
}

// AcpStopReasonForStatus preserves cancellation and autonomous limits ahead
// of the final assistant stop reason.
func AcpStopReasonForStatus(cancelled bool, status *core.AgentAutonomousStatus, assistantStopReason *types.StopReason) AcpStopReason {
	if cancelled {
		return AcpStopCancelled
	}
	if status != nil && status.Enabled {
		now := uint64(time.Now().UnixMilli())
		switch autonomousLimitReason(status, now) {
		case "MaxTokens":
			return AcpStopMaxTokens
		case "MaxContinuations", "MaxTurns", "TimeoutMs":
			return AcpStopMaxTurnRequests
		}
	}
	if assistantStopReason != nil && *assistantStopReason == types.StopReasonLength {
		return AcpStopMaxTokens
	}
	return AcpStopEndTurn
}

// BeehiveMeta wraps one typed payload under the sole reverse-domain key.
func BeehiveMeta(payload BeehiveSessionMeta) map[string]any {
	data, _ := json.Marshal(payload)
	var value map[string]any
	_ = json.Unmarshal(data, &value)
	return map[string]any{BeehiveMetaNamespace: value}
}

type BeehiveAutonomousMeta struct {
	Enabled           bool    `json:"enabled"`
	ContinuationsUsed uint64  `json:"continuationsUsed"`
	TurnsUsed         uint64  `json:"turnsUsed"`
	TokensUsed        uint64  `json:"tokensUsed"`
	GateAttempt       *uint64 `json:"gateAttempt,omitempty"`
	GateFailure       *string `json:"gateFailure,omitempty"`
	LimitReason       *string `json:"limitReason,omitempty"`
}
