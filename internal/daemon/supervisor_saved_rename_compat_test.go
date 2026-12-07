package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSupervisorSavedRenameRustHeaderAndWhitespace(t *testing.T) {
	agentDir := t.TempDir()
	dir := filepath.Join(agentDir, "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "fixture.jsonl")
	header := `{"type":"session","version":3,"id":"fixture","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work","parentSession":"parent","rlmDepth":0,"custom":true}`
	if err := os.WriteFile(path, []byte(header+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	supervisor := &Supervisor{registry: NewSessionRegistry(), roster: NewAgentRoster(), options: SupervisorOptions{AgentDir: agentDir}, pendingSessionNames: make(map[string]struct{})}
	payload, err := json.Marshal(map[string]string{"sessionPath": path, "name": "  Named fixture  "})
	if err != nil {
		t.Fatal(err)
	}
	request := clientCommandContext{ctx: context.Background(), envelope: ParsedDaemonCommand{ID: "rename", Type: "rename_saved_session"}, command: DaemonCommand{Type: "rename_saved_session", Payload: payload}}
	result, handled := supervisor.executeSavedSessionClientCommand(request)
	if !handled || len(result.Frames) != 1 {
		t.Fatalf("result = %#v, handled = %v", result, handled)
	}
	var response struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	if !response.Success {
		t.Fatalf("rename failed: %s", response.Error)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rows []json.RawMessage
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		rows = append(rows, line)
	}
	if len(rows) != 2 || string(rows[0]) != header {
		t.Fatalf("rewritten rows = %s", data)
	}
	var entry struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(rows[1], &entry); err != nil {
		t.Fatal(err)
	}
	if entry.Type != "session_info" || entry.Name != "Named fixture" {
		t.Fatalf("entry = %#v", entry)
	}
}
