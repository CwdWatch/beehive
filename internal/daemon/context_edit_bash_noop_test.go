package daemon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

func TestApplyEditedContextBashExecutionNullExitCodeIsNoop(t *testing.T) {
	dir := t.TempDir()
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "session.jsonl")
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
	before, err := os.ReadFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	edited := json.RawMessage(`{"role":"bashExecution","command":"echo hi","output":"hi\n","exitCode":null,"cancelled":false,"truncated":false,"timestamp":42}`)
	rebuilt := false
	changed, err := ApplyEditedContext(store, []json.RawMessage{edited}, []json.RawMessage{current}, time.UnixMilli(42), func([]SessionStoreEntry) error { rebuilt = true; return nil })
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	if changed || rebuilt || !bytes.Equal(before, after) {
		t.Fatalf("no-op changed=%v rebuilt=%v journal unchanged=%v", changed, rebuilt, bytes.Equal(before, after))
	}
}
