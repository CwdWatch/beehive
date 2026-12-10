package daemon

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestRenamePersistsRustOrderedNotice(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "session.jsonl")
	store.AppendSessionInfo("old")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{}, nil)
	setCreatedForTest(worker)
	worker.Core.Store = store
	if reply := worker.HandleRename("set_session_name", json.RawMessage(`{"name":"new"}`)); !reply.Success {
		t.Fatal(responseError(reply))
	}
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	lines, _, err := transcripts.Lines(context.Background(), core.SessionIDFromRef(store.Path), 0)
	if err != nil || len(lines) != 3 {
		t.Fatalf("rows = %q, error = %v", lines, err)
	}
	want := `,"customType":"session_renamed","content":"Session renamed ` + "`old` -> `new`" + `","display":true,"details":null}`
	if !strings.HasSuffix(lines[2], want) {
		t.Fatalf("notice = %s, want suffix %s", lines[2], want)
	}
}
