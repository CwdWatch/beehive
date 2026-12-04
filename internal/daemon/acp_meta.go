package daemon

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
	Subagents                  []BeehiveSubagentMeta    `json:"subagents,omitempty"`
	Autonomous                 *BeehiveAutonomousMeta   `json:"autonomous,omitempty"`
}
type BeehiveGoalMeta struct {
	Status      string  `json:"status"`
	Objective   *string `json:"objective,omitempty"`
	TokenBudget *uint64 `json:"tokenBudget,omitempty"`
	TokensUsed  *uint64 `json:"tokensUsed,omitempty"`
}
type BeehiveRefinementMeta struct {
	Status  string   `json:"status"`
	Summary *string  `json:"summary,omitempty"`
	Changes []string `json:"changes,omitempty"`
	Error   *string  `json:"error,omitempty"`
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
type BeehiveAutonomousMeta struct {
	Enabled           bool    `json:"enabled"`
	ContinuationsUsed uint64  `json:"continuationsUsed"`
	TurnsUsed         uint64  `json:"turnsUsed"`
	TokensUsed        uint64  `json:"tokensUsed"`
	GateAttempt       *uint64 `json:"gateAttempt,omitempty"`
	GateFailure       *string `json:"gateFailure,omitempty"`
	LimitReason       *string `json:"limitReason,omitempty"`
}
