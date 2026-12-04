package daemon

import "path/filepath"

type RLMChildMetadata struct {
	SpawnCode       *string
	RLMParentNodeID *string
	ParentSessionID *string
}
type RosterWalkRoot struct {
	SessionFile     string
	ActiveSessionID *string
}
type RLMChildLedgerEdge struct {
	ChildID string
	Parent  string
	Child   string
	Depth   uint32
	Name    string
}
type PassiveRLMChild struct {
	Edge                  RLMChildLedgerEdge
	Info                  map[string]any
	Metadata              RLMChildMetadata
	ParentActiveSessionID *string
}

func InactiveLifecycle(state *string, messageCount int) string {
	if state != nil && (*state == "archived" || *state == "crash") {
		return "archived"
	}
	if messageCount > 0 {
		return "live"
	}
	return "draft"
}

// PassiveChildSummary creates the common roster projection for an off-daemon child.
func PassiveChildSummary(child PassiveRLMChild) map[string]any {
	info := child.Info
	id := info["id"]
	row := map[string]any{"id": id, "lifecycle": InactiveLifecycle(stringPtr(info["state"]), rosterIntValue(info["messageCount"])), "activity": "idle", "isSessionActive": false, "activeSessionId": id, "sessionId": id, "sessionFile": info["path"], "sessionName": info["name"], "cwd": info["cwd"], "isStreaming": false, "isCompacting": false, "attachedClients": 0, "messageCount": info["messageCount"], "sessionActions": map[string]any{"queuedCount": 0, "steering": []any{}, "followUps": []any{}}, "created": info["created"], "modified": info["modified"], "lastActivityAt": info["modified"], "firstMessage": info["firstMessage"], "runtimeKind": "subagent", "parentSessionPath": child.Edge.Parent, "rlmDepth": child.Edge.Depth, "rlmChildId": child.Edge.ChildID, "rlmParentNodeId": child.Edge.ChildID}
	if child.ParentActiveSessionID != nil {
		row["parentActiveSessionId"] = *child.ParentActiveSessionID
	}
	if child.Metadata.ParentSessionID != nil {
		row["parentSessionId"] = *child.Metadata.ParentSessionID
	}
	if child.Metadata.SpawnCode != nil {
		row["spawnCode"] = *child.Metadata.SpawnCode
	}
	if child.Metadata.RLMParentNodeID != nil {
		row["rlmParentNodeId"] = *child.Metadata.RLMParentNodeID
	}
	for _, field := range []string{"thinkingLevel", "usage"} {
		if v, ok := info[field]; ok {
			row[field] = v
		}
	}
	return row
}
func stringPtr(v any) *string {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	return &s
}
func rosterIntValue(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	default:
		return 0
	}
}
func PassiveChildInfo(child PassiveRLMChild) map[string]any {
	info := map[string]any{}
	for k, v := range child.Info {
		info[k] = v
	}
	info["parentSessionPath"] = filepath.Clean(child.Edge.Parent)
	info["rlmDepth"] = child.Edge.Depth
	return info
}
