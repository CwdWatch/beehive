package daemon

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestApplyEditedContextBashExecutionNullExitCodeIsNoop(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	store := NewSessionFile(dir, nil, 0)
	store.Path = store.Header.ID
	transcripts, err := core.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	current, err := json.Marshal(struct {
		Role string `json:"role"`
		types.BashExecutionMessage
	}{Role: "bashExecution", BashExecutionMessage: types.BashExecutionMessage{Command: "echo hi", Output: "hi\n", Timestamp: 42}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.PersistEntry("message", map[string]json.RawMessage{"message": current}, "1970-01-01T00:00:00.042Z"); err != nil {
		t.Fatal(err)
	}
	before, _, err := transcripts.Lines(context.Background(), store.Path, 0)
	if err != nil {
		t.Fatal(err)
	}
	edited := json.RawMessage(`{"role":"bashExecution","command":"echo hi","output":"hi\n","exitCode":null,"cancelled":false,"truncated":false,"timestamp":42}`)
	rebuilt := false
	changed, err := ApplyEditedContext(store, []json.RawMessage{edited}, []json.RawMessage{current}, time.UnixMilli(42), func([]SessionStoreEntry) error { rebuilt = true; return nil })
	if err != nil {
		t.Fatal(err)
	}
	after, _, err := transcripts.Lines(context.Background(), store.Path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if changed || rebuilt || !reflect.DeepEqual(before, after) {
		t.Fatalf("no-op changed=%v rebuilt=%v journal unchanged=%v", changed, rebuilt, reflect.DeepEqual(before, after))
	}
}
