package daemon

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPassiveChildSummaryJSONOrder(t *testing.T) {
	child := PassiveRLMChild{Edge: RLMChildLedgerEdge{ChildID: "child", Parent: "/parent", Depth: 1}, Info: map[string]any{"id": "s", "path": "/child", "cwd": "/x", "messageCount": 0, "created": "c", "modified": "m"}}
	raw, err := json.Marshal(PassiveChildSummary(child))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":"s","lifecycle":"draft","activity":"idle","isSessionActive":false,"activeSessionId":"s","sessionId":"s","sessionFile":"/child","sessionName":null,"cwd":"/x","isStreaming":false,"isCompacting":false,"attachedClients":0,"messageCount":0,"sessionActions":{"queuedCount":0,"steering":[],"followUps":[]},"created":"c","modified":"m","lastActivityAt":"m","firstMessage":null,"runtimeKind":"subagent","parentSessionPath":"/parent","rlmDepth":1,"rlmChildId":"child","rlmParentNodeId":"child"}`
	if strings.TrimSpace(string(raw)) != want {
		t.Fatalf("got %s\nwant %s", raw, want)
	}
}
