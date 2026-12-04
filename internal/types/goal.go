package types

type GoalStatus string

const (
	GoalStatusIdle          GoalStatus = "idle"
	GoalStatusActive        GoalStatus = "active"
	GoalStatusPaused        GoalStatus = "paused"
	GoalStatusBudgetLimited GoalStatus = "budget_limited"
	GoalStatusComplete      GoalStatus = "complete"
	GoalStatusError         GoalStatus = "error"
)

func (s GoalStatus) Slug() string { return string(s) }

type GoalState struct {
	Active            bool       `json:"active"`
	Status            GoalStatus `json:"status"`
	GoalID            *string    `json:"goalId,omitempty"`
	Objective         *string    `json:"objective,omitempty"`
	TokenBudget       *uint64    `json:"tokenBudget,omitempty"`
	TokensUsed        uint64     `json:"tokensUsed"`
	TimeUsedSeconds   uint64     `json:"timeUsedSeconds"`
	ContinuationsUsed uint64     `json:"continuationsUsed"`
	CreatedAt         *uint64    `json:"createdAt,omitempty"`
	NoProgressStreak  *uint32    `json:"noProgressStreak,omitempty"`
	NoProgressTurnMs  *int64     `json:"noProgressTurnMs,omitempty"`
	UpdatedAt         *uint64    `json:"updatedAt,omitempty"`
	LastReason        *string    `json:"lastReason,omitempty"`
	LastError         *string    `json:"lastError,omitempty"`
}

func EmptyGoalState() GoalState { return GoalState{Status: GoalStatusIdle} }
