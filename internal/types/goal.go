package types

import (
	"bytes"
	"encoding/json"
	"fmt"
)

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

func (s GoalStatus) MarshalJSON() ([]byte, error) {
	if !validGoalStatus(s) {
		return nil, fmt.Errorf("unknown goal status %q", s)
	}
	return json.Marshal(string(s))
}

func (s *GoalStatus) UnmarshalJSON(raw []byte) error {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return fmt.Errorf("goal status cannot be null")
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	status := GoalStatus(value)
	if !validGoalStatus(status) {
		return fmt.Errorf("unknown goal status %q", status)
	}
	*s = status
	return nil
}

func validGoalStatus(status GoalStatus) bool {
	switch status {
	case GoalStatusIdle, GoalStatusActive, GoalStatusPaused, GoalStatusBudgetLimited, GoalStatusComplete, GoalStatusError:
		return true
	default:
		return false
	}
}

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

func (s *GoalState) UnmarshalJSON(raw []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	if fields == nil {
		return fmt.Errorf("expected goal state object")
	}
	for _, field := range []string{"active", "status", "tokensUsed", "timeUsedSeconds", "continuationsUsed"} {
		value, ok := fields[field]
		if ok && bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return fmt.Errorf("goal state field %s cannot be null", field)
		}
	}
	// encoding/json matches struct fields case-insensitively; serde does not.
	// Keep only the exact field names before decoding the captured state.
	for key := range fields {
		switch key {
		case "active", "status", "goalId", "objective", "tokenBudget", "tokensUsed",
			"timeUsedSeconds", "continuationsUsed", "createdAt", "noProgressStreak",
			"noProgressTurnMs", "updatedAt", "lastReason", "lastError":
		default:
			delete(fields, key)
		}
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	type alias GoalState
	value := alias(EmptyGoalState())
	if err := json.Unmarshal(filtered, &value); err != nil {
		return err
	}
	*s = GoalState(value)
	return nil
}
