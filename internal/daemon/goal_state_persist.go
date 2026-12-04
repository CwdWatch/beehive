package daemon

import (
	"encoding/json"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

const GoalStateCustomType = "thread_goal_state"

// PersistedGoalEntry is the custom-entry shape needed to recover goal state from a session branch.
type PersistedGoalEntry struct {
	Type       string          `json:"type"`
	CustomType string          `json:"customType"`
	Data       json.RawMessage `json:"data"`
}

// GoalStateInBranch returns the newest valid goal-state custom entry on the active branch.
func GoalStateInBranch(entries []PersistedGoalEntry) *types.GoalState {
	for i := len(entries) - 1; i >= 0; i-- {
		entry := entries[i]
		if entry.Type != "custom" || entry.CustomType != GoalStateCustomType || !validPersistedGoal(entry.Data) {
			continue
		}
		var state types.GoalState
		if json.Unmarshal(entry.Data, &state) != nil {
			continue
		}
		return &state
	}
	return nil
}

func validPersistedGoal(data json.RawMessage) bool {
	var m map[string]json.RawMessage
	if json.Unmarshal(data, &m) != nil || len(m) == 0 {
		return false
	}
	var active bool
	var status string
	if json.Unmarshal(m["active"], &active) != nil || json.Unmarshal(m["status"], &status) != nil {
		return false
	}
	return (active && status == "active") || (!active && strings.Contains("|idle|paused|budget_limited|complete|error|", "|"+status+"|"))
}
