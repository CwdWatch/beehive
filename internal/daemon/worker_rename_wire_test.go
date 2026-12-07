package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenamePersistsRustOrderedNotice(t *testing.T) {
	dir := t.TempDir()
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "session.jsonl")
	store.AppendSessionInfo("old")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{}, nil)
	worker.Core.Created = true
	worker.Core.Store = store
	if reply := worker.HandleRename("set_session_name", json.RawMessage(`{"name":"new"}`)); !reply.Success {
		t.Fatal(responseError(reply))
	}
	data, err := os.ReadFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 4 {
		t.Fatalf("rows = %q", data)
	}
	want := `,"customType":"session_renamed","content":"Session renamed ` + "`old` -> `new`" + `","display":true,"details":null}`
	if !strings.HasSuffix(lines[3], want) {
		t.Fatalf("notice = %s, want suffix %s", lines[3], want)
	}
}
