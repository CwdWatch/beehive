package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

const GoalStateCustomType = core.GoalStateCustomType

func validPersistedGoal(data json.RawMessage) bool {
	var m map[string]json.RawMessage
	if json.Unmarshal(data, &m) != nil || len(m) == 0 {
		return false
	}
	var active bool
	var status string
	if raw, ok := m["active"]; !ok || json.Unmarshal(raw, &active) != nil {
		return false
	}
	if raw, ok := m["status"]; !ok || json.Unmarshal(raw, &status) != nil {
		return false
	}
	switch status {
	case "idle", "active", "paused", "budget_limited", "complete", "error":
	default:
		return false
	}
	for _, key := range []string{"tokensUsed", "timeUsedSeconds", "continuationsUsed"} {
		raw, ok := m[key]
		if !ok || string(raw) == "null" {
			return false
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var value any
		if dec.Decode(&value) != nil {
			return false
		}
		if _, ok := value.(json.Number); !ok {
			return false
		}
	}
	_ = active
	return true
}

// GoalStateInSessionStore scans the loaded active branch from newest to oldest.
func GoalStateInSessionStore(store *SessionFile) *types.GoalState {
	entries := store.Branch()
	for i := len(entries) - 1; i >= 0; i-- {
		if state := goalStateFromStoreEntry(entries[i]); state != nil {
			return state
		}
	}
	return nil
}

func goalStateFromStoreEntry(e SessionStoreEntry) *types.GoalState {
	if e.Type != "custom" {
		return nil
	}
	var custom string
	if json.Unmarshal(e.Fields["customType"], &custom) != nil || custom != GoalStateCustomType || !validPersistedGoal(e.Fields["data"]) {
		return nil
	}
	var state types.GoalState
	if json.Unmarshal(e.Fields["data"], &state) != nil {
		return nil
	}
	state = core.NormalizeGoalState(state)
	return &state
}

// PersistedGoalState reads the active branch from a session JSONL file.
func PersistedGoalState(path string) (*types.GoalState, error) {
	if path == "" {
		return nil, nil
	}
	if window, err := openSessionWindow(path); err == nil && window != nil {
		return window.GoalState(), nil
	}
	store, err := OpenSessionFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("open session goal state: %w", err)
	}
	return GoalStateInSessionStore(store), nil
}
