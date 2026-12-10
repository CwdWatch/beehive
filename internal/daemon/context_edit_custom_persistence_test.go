package daemon

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestEditedCustomMessagePersistenceAndReapply(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	store := NewSessionFile(dir, nil, 0)
	store.Path = store.Header.ID
	edited := json.RawMessage(`{"role":"custom","timestamp":42,"extra":{"z":1,"a":2},"details":null,"display":true,"content":"hello","customType":"notice"}`)
	changed, err := ApplyEditedContext(store, []json.RawMessage{edited}, nil, time.UnixMilli(42), nil)
	if err != nil || !changed {
		t.Fatalf("first edit: changed=%v err=%v", changed, err)
	}
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	before, _, err := transcripts.Lines(context.Background(), store.Path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != 2 {
		t.Fatalf("expected header, compaction, message: %s", before)
	}
	var row struct {
		Message json.RawMessage `json:"message"`
	}
	if err := json.Unmarshal([]byte(before[1]), &row); err != nil {
		t.Fatal(err)
	}
	want := `{"role":"custom","customType":"notice","content":"hello","display":true,"timestamp":42,"extra":{"z":1,"a":2}}`
	if string(row.Message) != want {
		t.Errorf("persisted custom message:\n got: %s\nwant: %s", row.Message, want)
	}
	sessionContext := core.BuildSessionContext(store.BranchFileEntries(), store.ActiveLeafID())
	current := make([]json.RawMessage, len(sessionContext.Messages))
	for i, message := range sessionContext.Messages {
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
	after, _, err := transcripts.Lines(context.Background(), store.Path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if changed || rebuilt || !reflect.DeepEqual(before, after) {
		t.Errorf("reapply: changed=%v rebuilt=%v unchanged=%v current=%s", changed, rebuilt, reflect.DeepEqual(before, after), current)
	}
}
