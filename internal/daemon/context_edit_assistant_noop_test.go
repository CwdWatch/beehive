package daemon

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestReapplyTypedAssistantWithNullResponseIDIsNoop(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	store := NewSessionFile(dir, nil, 0)
	store.Path = store.Header.ID
	transcripts, err := core.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	edited := json.RawMessage(`{"role":"assistant","timestamp":42,"responseId":null,"stopReason":"tool_calls","usage":{"cost":{"total":0,"cacheWrite":0,"cacheRead":0,"output":0,"input":0},"totalTokens":0,"cacheWrite":0,"cacheRead":0,"output":0,"input":0},"model":"m","provider":"p","api":"openai-completions","content":[{"type":"text","text":"hello"}]}`)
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
	before, _, err := transcripts.Lines(context.Background(), store.Path, 0)
	if err != nil {
		t.Fatal(err)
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
		t.Fatalf("reapply: changed=%v rebuilt=%v unchanged=%v current=%s", changed, rebuilt, reflect.DeepEqual(before, after), current)
	}
}
