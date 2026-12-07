package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSavedDeleteMissingFileReturnsSuccessfulResponseWithFailureResult(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	path := filepath.Join(t.TempDir(), "missing.jsonl")
	payload, err := json.Marshal(map[string]string{"sessionPath": path})
	if err != nil {
		t.Fatal(err)
	}
	s := &Supervisor{registry: NewSessionRegistry(), roster: NewAgentRoster()}
	request := clientCommandContext{ctx: context.Background(), envelope: ParsedDaemonCommand{ID: "delete", Type: "delete_saved_session"}, command: DaemonCommand{Type: "delete_saved_session", Payload: payload}}
	result, handled := s.executeSavedSessionClientCommand(request)
	if !handled || len(result.Frames) != 1 {
		t.Fatalf("result = %#v, handled = %v", result, handled)
	}
	var response struct {
		Success bool `json:"success"`
		Data    struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		} `json:"data"`
		Error any `json:"error"`
	}
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	if !response.Success || response.Data.OK || response.Data.Error == "" || response.Error != nil {
		t.Fatalf("response = %s", result.Frames[0])
	}
}

func TestSearchSessionContentReturnsArrayForNoMatches(t *testing.T) {
	dir := t.TempDir()
	fixture := `{"type":"session","version":3,"id":"saved-id","timestamp":"2024-01-01T00:00:00.000Z","cwd":"/tmp"}` + "\n" + `{"type":"message","message":{"role":"user","content":"hello world"}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "session.jsonl"), []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	s := &Supervisor{}
	for _, tc := range []struct{ query, want string }{{"hello", `["saved-id"]`}, {"absent", `[]`}, {"", `[]`}} {
		payload, err := json.Marshal(map[string]string{"sessionDir": dir, "query": tc.query})
		if err != nil {
			t.Fatal(err)
		}
		request := clientCommandContext{ctx: context.Background(), envelope: ParsedDaemonCommand{ID: "search", Type: "search_session_content"}, command: DaemonCommand{Type: "search_session_content", Payload: payload}}
		result, handled := s.executeSavedSessionClientCommand(request)
		if !handled || len(result.Frames) != 1 {
			t.Fatalf("result = %#v, handled = %v", result, handled)
		}
		var response struct {
			Success bool `json:"success"`
			Data    struct {
				SessionIDs json.RawMessage `json:"sessionIds"`
			} `json:"data"`
		}
		if err := json.Unmarshal(result.Frames[0], &response); err != nil {
			t.Fatal(err)
		}
		if !response.Success || string(response.Data.SessionIDs) != tc.want {
			t.Errorf("query %q: response = %s, want sessionIds %s", tc.query, result.Frames[0], tc.want)
		}
	}
}
