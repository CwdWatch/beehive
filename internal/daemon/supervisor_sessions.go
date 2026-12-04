package daemon

import "encoding/json"

// SavedSessionSummary builds the inactive-session summary exposed by list --all.
func SavedSessionSummary(info SessionInfo) map[string]any {
	lifecycle := "draft"
	if info.State != nil && (*info.State == "archived" || *info.State == "crash") {
		lifecycle = "archived"
	} else if info.MessageCount > 0 {
		lifecycle = "live"
	}
	row := map[string]any{"id": info.ID, "lifecycle": lifecycle, "activity": "idle", "isSessionActive": false, "activeSessionId": info.ID, "sessionId": info.ID, "sessionFile": info.Path, "sessionName": info.Name, "cwd": info.Cwd, "isStreaming": false, "isCompacting": false, "attachedClients": 0, "messageCount": info.MessageCount, "sessionActions": map[string]any{"queuedCount": 0, "steering": []any{}, "followUps": []any{}}, "created": info.Created, "modified": info.Modified, "firstMessage": info.FirstMessage, "rlmDepth": info.RLMDepth}
	if info.ParentSessionPath != nil {
		row["parentSessionPath"] = *info.ParentSessionPath
	}
	if info.ThinkingLevel != nil {
		row["thinkingLevel"] = *info.ThinkingLevel
	}
	if info.Usage != nil {
		row["usage"] = info.Usage
	}
	return row
}

// OfflineSessionSummary is the recovering-row fallback for an unreachable worker.
func OfflineSessionSummary(workerID string) map[string]any {
	return map[string]any{"id": workerID, "lifecycle": "recovering", "activity": "idle", "isSessionActive": false, "sessionId": "", "cwd": "", "isStreaming": false, "isCompacting": false, "attachedClients": 0, "messageCount": 0, "sessionActions": map[string]any{"queuedCount": 0, "steering": []any{}, "followUps": []any{}}}
}

// SavedSessionRow builds the catalog row for a scanned session.
func SavedSessionRow(info SessionInfo, persistentShells map[string][]json.RawMessage, factorySpecs map[string]int) map[string]any {
	row := map[string]any{"path": info.Path, "id": info.ID, "cwd": info.Cwd, "rlmDepth": info.RLMDepth, "created": info.Created, "modified": info.Modified, "messageCount": info.MessageCount, "firstMessage": info.FirstMessage}
	if info.State != nil {
		row["state"] = map[string]any{"status": *info.State}
	}
	if info.Name != nil {
		row["name"] = *info.Name
	}
	if info.ParentSessionPath != nil {
		row["parentSessionPath"] = *info.ParentSessionPath
	}
	if info.Model != nil {
		row["model"] = map[string]any{"provider": info.Model[0], "modelId": info.Model[1]}
	}
	if info.Usage != nil {
		row["usage"] = info.Usage
	}
	if info.DeletedDescendantUsage != nil {
		row["deletedDescendantUsage"] = info.DeletedDescendantUsage
	}
	if info.ThinkingLevel != nil {
		row["thinkingLevel"] = *info.ThinkingLevel
	}
	if shells, ok := persistentShells[info.ID]; ok {
		row["persistentShells"] = shells
	}
	if count, ok := factorySpecs[info.ID]; ok {
		row["factorySpecs"] = count
	}
	return row
}
