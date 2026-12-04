package daemon

import (
	"encoding/json"
	"path/filepath"
)

// FamilyDescendsFrom walks parent links from start to any root, stopping safely on cycles.
func FamilyDescendsFrom(parentByChild map[string]string, start string, roots map[string]struct{}) bool {
	visited := make(map[string]struct{})
	current := filepath.Clean(start)
	for {
		if _, seen := visited[current]; seen {
			return false
		}
		visited[current] = struct{}{}
		if _, root := roots[current]; root {
			return true
		}
		parent, ok := parentByChild[current]
		if !ok {
			return false
		}
		current = filepath.Clean(parent)
	}
}

// SeededRosterSummary builds the passive display row from a live ledger edge alone.
// Hydration is deliberately separate so a roster collision never opens the child transcript.
func SeededRosterSummary(edge RlmLedgerEdge) (string, json.RawMessage, string) {
	child := filepath.Clean(edge.Child)
	sessionID := filepath.Base(child)
	sessionID = sessionID[:len(sessionID)-len(filepath.Ext(sessionID))]
	cwd := filepath.Dir(child)
	summary, _ := json.Marshal(map[string]any{
		"id": sessionID, "lifecycle": "live", "activity": "idle", "isSessionActive": false,
		"runtimeKind": "subagent", "rlmDepth": edge.Depth, "sessionId": sessionID,
		"sessionFile": edge.Child, "sessionName": edge.Name, "cwd": cwd,
		"isStreaming": false, "isCompacting": false, "attachedClients": 0,
		"messageCount": 0, "parentSessionPath": edge.Parent, "rlmChildId": edge.ChildID,
	})
	return sessionID, summary, child
}

// HydrateSeededRosterSummary fills durable display fields after the edge-only row is visible.
// It returns false when the source transcript cannot be read; in that case callers retain the
// dirname fallback and may retry hydration later.
func HydrateSeededRosterSummary(summary json.RawMessage, file string) (json.RawMessage, bool) {
	info, ok := ReadSessionInfo(file)
	if !ok {
		return summary, false
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(summary, &object) != nil || object == nil {
		return summary, false
	}
	put := func(key string, value any) {
		encoded, err := json.Marshal(value)
		if err == nil {
			object[key] = encoded
		}
	}
	put("cwd", info.Cwd)
	if info.Model != nil {
		put("model", map[string]string{"provider": info.Model[0], "modelId": info.Model[1]})
	}
	if info.ThinkingLevel != nil {
		put("thinkingLevel", *info.ThinkingLevel)
	}
	if info.Usage != nil {
		put("usage", info.Usage)
	}
	encoded, err := json.Marshal(object)
	return encoded, err == nil
}
