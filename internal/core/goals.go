package core

import (
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
	"strings"
	"unicode/utf8"
)

const (
	GoalStateCustomType         = "thread_goal_state"
	GoalContextCustomType       = "goal_context"
	MaxThreadGoalObjectiveChars = 4000
)

type GoalContextKind string

const (
	GoalContextContinuation     GoalContextKind = "continuation"
	GoalContextBudgetLimit      GoalContextKind = "budget_limit"
	GoalContextObjectiveUpdated GoalContextKind = "objective_updated"
)

type SerializedGoal struct {
	GoalID          *string          `json:"goal_id,omitempty"`
	Objective       string           `json:"objective"`
	Status          types.GoalStatus `json:"status"`
	TokenBudget     *uint64          `json:"token_budget,omitempty"`
	TokensUsed      uint64           `json:"tokens_used"`
	TimeUsedSeconds uint64           `json:"time_used_seconds"`
	CreatedAt       *uint64          `json:"created_at,omitempty"`
	UpdatedAt       *uint64          `json:"updated_at,omitempty"`
}
type GoalHostResponse struct {
	Goal                   *SerializedGoal `json:"goal"`
	RemainingTokens        *uint64         `json:"remaining_tokens"`
	CompletionBudgetReport *string         `json:"completion_budget_report"`
}
type GoalContextDetails struct {
	Kind              GoalContextKind  `json:"kind"`
	GoalID            *string          `json:"goalId,omitempty"`
	Objective         string           `json:"objective"`
	Status            types.GoalStatus `json:"status"`
	ContinuationsUsed uint64           `json:"continuationsUsed"`
}

func GoalUpdateDedupeProjection(s types.GoalState) types.GoalState {
	s.TimeUsedSeconds = 0
	s.UpdatedAt = nil
	return s
}
func NormalizeGoalState(s types.GoalState) types.GoalState {
	if s.CreatedAt == nil && (s.GoalID != nil || s.Objective != nil) {
		s.CreatedAt = s.UpdatedAt
	}
	s.Active = s.Status == types.GoalStatusActive
	return s
}
func ValidateGoalObjective(value string) (string, error) {
	objective := strings.TrimSpace(value)
	if objective == "" {
		return "", fmt.Errorf("Goal objective must not be empty.")
	}
	if utf8.RuneCountInString(objective) > MaxThreadGoalObjectiveChars {
		return "", fmt.Errorf("Goal objective must be at most %d characters.", MaxThreadGoalObjectiveChars)
	}
	return objective, nil
}
func ValidateGoalBudget(v *uint64) (*uint64, error) {
	if v != nil && *v == 0 {
		return nil, fmt.Errorf("Goal token budget must be a positive integer.")
	}
	return v, nil
}
func GoalTokenDeltaForUsage(input, output int64) uint64 {
	var n uint64
	if input > 0 {
		n += uint64(input)
	}
	if output > 0 {
		n += uint64(output)
	}
	return n
}
