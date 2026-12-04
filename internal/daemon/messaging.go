package daemon

import "path/filepath"

// LedgerChildEdge is the selector-facing portion of a persisted child edge.
type LedgerChildEdge struct {
	Name    string
	ChildID string
	Child   string
}

// LedgerEdgeMatches accepts the child name, id, or session-file stem.
func LedgerEdgeMatches(edge LedgerChildEdge, selector string) bool {
	return edge.Name == selector || edge.ChildID == selector || filepath.Base(edge.Child) != "" && trimExtension(filepath.Base(edge.Child)) == selector
}
func trimExtension(path string) string { ext := filepath.Ext(path); return path[:len(path)-len(ext)] }

// SenderEndpointFromSummary builds the sender wire object and preserves its durable family edge.
func SenderEndpointFromSummary(summary map[string]any, clientID string) map[string]any {
	active := summary["activeSessionId"]
	if active == nil {
		active = summary["id"]
	}
	runtime := summary["runtimeKind"]
	if runtime == nil {
		runtime = "top-level"
	}
	sender := map[string]any{"activeSessionId": active, "sessionId": summary["sessionId"], "runtimeKind": runtime, "clientId": clientID}
	if name, ok := summary["sessionName"].(string); ok && name != "" {
		sender["sessionName"] = name
	}
	for _, field := range []string{"parentActiveSessionId", "parentSessionId", "parentSessionPath"} {
		if value, ok := summary[field].(string); ok && value != "" {
			sender[field] = value
		}
	}
	return sender
}
