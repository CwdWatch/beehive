package daemon

import (
	"encoding/json"
	"path/filepath"

	"github.com/csmoke66/beehive/internal/types"
)

type RLMChildMetadata struct{ SpawnCode, RLMParentNodeID, ParentSessionID *string }
type RosterWalkRoot struct {
	SessionFile     string
	ActiveSessionID *string
}
type RLMChildLedgerEdge struct {
	ChildID, Parent, Child string
	Depth                  uint32
	Name                   string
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

// RLMChildMetadataForEdge hydrates display-only metadata without changing ledger topology.
func RLMChildMetadataForEdge(agentDir string, edge RLMChildLedgerEdge, registryCache map[string][]LegacyRLMSubagentEntry) RLMChildMetadata {
	if display := ReadRLMSubagentDisplay(agentDir, filepath.Dir(edge.Child)); display != nil && display.ChildID == edge.ChildID {
		return RLMChildMetadata{SpawnCode: display.SpawnCode, RLMParentNodeID: display.RLMParentNodeID}
	}
	parent := edge.Parent
	registry, ok := registryCache[parent]
	if !ok {
		registry = readImportedLegacyRegistry(agentDir, parent)
		registryCache[parent] = registry
	}
	for _, entry := range registry {
		if entry.ChildID == edge.ChildID {
			metadata := RLMChildMetadata{SpawnCode: entry.SpawnCode, RLMParentNodeID: entry.RLMParentNodeID}
			if entry.ParentSessionID != "" {
				value := entry.ParentSessionID
				metadata.ParentSessionID = &value
			}
			return metadata
		}
	}
	return RLMChildMetadata{}
}

// WalkPassiveRLMChildren follows live ledger edges from saved and resident roots.
func WalkPassiveRLMChildren(ledger *RLMChildLedger, roots []RosterWalkRoot) ([]PassiveRLMChild, error) {
	edges, err := ledger.LiveEdges()
	if err != nil {
		return nil, err
	}
	byParent := map[string][]RlmLedgerEdge{}
	for _, edge := range edges {
		key := CanonicalSessionPath(edge.Parent)
		byParent[key] = append(byParent[key], edge)
	}
	residents := map[string]string{}
	visited := map[string]bool{}
	queue := make([]string, 0, len(roots))
	for _, root := range roots {
		key := CanonicalSessionPath(root.SessionFile)
		queue = append(queue, key)
		visited[key] = true
		if root.ActiveSessionID != nil {
			residents[key] = *root.ActiveSessionID
		}
	}
	cache := map[string][]LegacyRLMSubagentEntry{}
	walked := []PassiveRLMChild{}
	for len(queue) > 0 {
		parent := queue[0]
		queue = queue[1:]
		for _, edge := range byParent[parent] {
			childPath := CanonicalSessionPath(edge.Child)
			if visited[childPath] {
				continue
			}
			visited[childPath] = true
			if _, resident := residents[childPath]; resident {
				queue = append(queue, childPath)
				continue
			}
			info, ok := ReadSessionInfo(childPath)
			if !ok {
				continue
			}
			edgeView := RLMChildLedgerEdge{ChildID: edge.ChildID, Parent: edge.Parent, Child: edge.Child, Depth: edge.Depth, Name: edge.Name}
			metadata := RLMChildMetadataForEdge(ledger.agentDir, edgeView, cache)
			var parentActive *string
			if id, ok := residents[CanonicalSessionPath(edge.Parent)]; ok {
				value := id
				parentActive = &value
			}
			walked = append(walked, PassiveRLMChild{Edge: edgeView, Info: sessionInfoMap(info), Metadata: metadata, ParentActiveSessionID: parentActive})
			queue = append(queue, childPath)
		}
	}
	return walked, nil
}

type passiveSummary map[string]any

func (row passiveSummary) MarshalJSON() ([]byte, error) {
	object := types.NewOrderedObject()
	for _, key := range []string{"id", "lifecycle", "activity", "isSessionActive", "activeSessionId", "sessionId", "sessionFile", "sessionName", "cwd", "isStreaming", "isCompacting", "attachedClients", "messageCount", "sessionActions", "created", "modified", "lastActivityAt", "firstMessage", "runtimeKind", "parentSessionPath", "rlmDepth", "rlmChildId", "rlmParentNodeId", "parentActiveSessionId", "parentSessionId", "spawnCode", "thinkingLevel", "usage"} {
		value, ok := row[key]
		if !ok {
			continue
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		object.Set(key, raw)
	}
	return json.Marshal(object)
}

func PassiveChildSummary(child PassiveRLMChild) passiveSummary {
	info := child.Info
	id := info["id"]
	row := map[string]any{"id": id, "lifecycle": InactiveLifecycle(stringPtr(info["state"]), rosterIntValue(info["messageCount"])), "activity": "idle", "isSessionActive": false, "activeSessionId": id, "sessionId": id, "sessionFile": info["path"], "sessionName": info["name"], "cwd": info["cwd"], "isStreaming": false, "isCompacting": false, "attachedClients": 0, "messageCount": info["messageCount"], "sessionActions": struct {
		QueuedCount int   `json:"queuedCount"`
		Steering    []any `json:"steering"`
		FollowUps   []any `json:"followUps"`
	}{0, []any{}, []any{}}, "created": info["created"], "modified": info["modified"], "lastActivityAt": info["modified"], "firstMessage": info["firstMessage"], "runtimeKind": "subagent", "parentSessionPath": child.Edge.Parent, "rlmDepth": child.Edge.Depth, "rlmChildId": child.Edge.ChildID, "rlmParentNodeId": child.Edge.ChildID}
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
	return passiveSummary(row)
}
func rosterStringPointer(v any) *string {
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
