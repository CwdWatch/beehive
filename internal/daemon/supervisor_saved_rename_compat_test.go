package daemon

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestSupervisorSavedRenameRustHeaderAndWhitespace(t *testing.T) {
	header := `{"type":"session","version":3,"id":"fixture","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work","parentSession":"parent","rlmDepth":0,"custom":true}`
	path := seedDBTranscript(t, header)
	agentDir := os.Getenv("BEEHIVE_CODING_AGENT_DIR")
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
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	gotHeader, err := transcripts.Header(context.Background(), path)
	if err != nil || gotHeader != header {
		t.Fatalf("header = %q, error = %v", gotHeader, err)
	}
	rows, _, err := transcripts.Lines(context.Background(), path, 0)
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows = %v, error = %v", rows, err)
	}
	var entry struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(rows[0]), &entry); err != nil {
		t.Fatal(err)
	}
	if entry.Type != "session_info" || entry.Name != "Named fixture" {
		t.Fatalf("entry = %#v", entry)
	}
}
