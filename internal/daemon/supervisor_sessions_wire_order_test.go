package daemon

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSavedSessionSummaryWireOrder(t *testing.T) {
	row := SavedSessionSummary(SessionInfo{ID: "id", Path: "path", Cwd: "cwd", MessageCount: 1, FirstMessage: "hello"})
	got, err := json.Marshal(savedSessionSummaryJSON(row))
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"id":"id","lifecycle":"live","activity":"idle","isSessionActive":false,"activeSessionId":"id","sessionId":"id","sessionFile":"path","sessionName":null,"cwd":"cwd","isStreaming":false,"isCompacting":false,"attachedClients":0,"messageCount":1,"sessionActions":{"queuedCount":0,"steering":[],"followUps":[]},"created":"","modified":"","firstMessage":"hello","rlmDepth":0}`
	if string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestSavedSessionListRowWireOrder(t *testing.T) {
	name, state, parent, thinking := "name", "live", "parent", "high"
	model := [2]string{"provider", "model"}
	row := SavedSessionRow(SessionInfo{Path: "path", ID: "id", Cwd: "cwd", RLMDepth: 1, Created: "created", Modified: "modified", MessageCount: 2, FirstMessage: "first", Name: &name, State: &state, ParentSessionPath: &parent, Model: &model, ThinkingLevel: &thinking}, map[string][]any{"id": {"shell"}}, map[string]int{"id": 3})
	want := `{"path":"path","id":"id","cwd":"cwd","rlmDepth":1,"created":"created","modified":"modified","messageCount":2,"firstMessage":"first","state":{"status":"live"},"name":"name","parentSessionPath":"parent","model":{"provider":"provider","modelId":"model"},"thinkingLevel":"high","persistentShells":["shell"],"factorySpecs":3}`
	item, err := json.Marshal(SessionListItemFrame("cmd", row, nil))
	if err != nil {
		t.Fatal(err)
	}
	response := marshalDaemonResponse(DaemonResponse{Type: "list_saved_sessions", Success: true, Data: SavedSessionListResult{Sessions: []map[string]any{row}}})
	for _, got := range [][]byte{item, response} {
		if !strings.Contains(string(got), want) {
			t.Fatalf("row order: got %s, want row %s", got, want)
		}
	}
}
