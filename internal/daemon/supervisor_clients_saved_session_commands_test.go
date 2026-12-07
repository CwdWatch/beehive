package daemon

import (
	"context"
	"encoding/json"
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
