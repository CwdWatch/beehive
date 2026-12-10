package daemon

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestReapplyTypedToolResultWithEmptyNameAndNullDetailsIsNoop(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	store := NewSessionFile(dir, nil, 0)
	store.Path = store.Header.ID
	transcripts, err := core.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	edited := json.RawMessage(`{"role":"toolResult","toolCallId":"c","toolName":"","content":[],"details":null,"isError":false,"timestamp":42}`)
	changed, err := ApplyEditedContext(store, []json.RawMessage{edited}, nil, time.UnixMilli(42), nil)
	if err != nil || !changed {
		t.Fatalf("first edit: changed=%v err=%v", changed, err)
	}
	sessionContext := core.BuildSessionContext(store.BranchFileEntries(), store.ActiveLeafID())
	current := make([]json.RawMessage, len(sessionContext.Messages))
	for i, message := range sessionContext.Messages {
		current[i], err = json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
	}
	before, _, err := transcripts.Lines(context.Background(), store.Header.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	rebuilt := false
	changed, err = ApplyEditedContext(store, []json.RawMessage{edited}, current, time.UnixMilli(42), func([]SessionStoreEntry) error { rebuilt = true; return nil })
	if err != nil {
		t.Fatal(err)
	}
	after, _, err := transcripts.Lines(context.Background(), store.Header.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if changed || rebuilt || !reflect.DeepEqual(before, after) {
		t.Fatalf("reapply: changed=%v rebuilt=%v unchanged=%v current=%s", changed, rebuilt, reflect.DeepEqual(before, after), current)
	}
	for _, different := range []json.RawMessage{
		json.RawMessage(`{"role":"toolResult","toolCallId":"c","toolName":"bash","content":[],"isError":false,"timestamp":42}`),
		json.RawMessage(`{"role":"toolResult","toolCallId":"c","content":[],"details":{},"isError":false,"timestamp":42}`),
	} {
		if jsonEquivalent(edited, different) {
			t.Fatalf("distinct tool result considered equal: %s", different)
		}
	}
}
