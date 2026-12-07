package daemon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestEditedCustomMessagePersistenceAndReapply(t *testing.T) {
	dir := t.TempDir()
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "session.jsonl")
	edited := json.RawMessage(`{"role":"custom","timestamp":42,"extra":{"z":1,"a":2},"details":null,"display":true,"content":"hello","customType":"notice"}`)
	changed, err := ApplyEditedContext(store, []json.RawMessage{edited}, nil, time.UnixMilli(42), nil)
	if err != nil || !changed {
		t.Fatalf("first edit: changed=%v err=%v", changed, err)
	}
	before, err := os.ReadFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(before)), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected header, compaction, message: %s", before)
	}
	var row struct {
		Message json.RawMessage `json:"message"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &row); err != nil {
		t.Fatal(err)
	}
	want := `{"role":"custom","customType":"notice","content":"hello","display":true,"timestamp":42,"extra":{"z":1,"a":2}}`
	if string(row.Message) != want {
		t.Errorf("persisted custom message:\n got: %s\nwant: %s", row.Message, want)
	}
	context := core.BuildSessionContext(store.BranchFileEntries(), store.ActiveLeafID())
	current := make([]json.RawMessage, len(context.Messages))
	for i, message := range context.Messages {
		current[i], err = json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
	}
	rebuilt := false
	changed, err = ApplyEditedContext(store, []json.RawMessage{edited}, current, time.UnixMilli(42), func([]SessionStoreEntry) error { rebuilt = true; return nil })
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	if changed || rebuilt || !bytes.Equal(before, after) {
		t.Errorf("reapply: changed=%v rebuilt=%v unchanged=%v current=%s", changed, rebuilt, bytes.Equal(before, after), current)
	}
}
