package daemon

import (
	"context"
	"encoding/json"

	"github.com/csmoke66/beehive/internal/core"
	"testing"
	"time"
)

func TestApplyEditedContextPersistsTypedAssistantMessage(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(AgentDirEnv, dir)
	store := NewSessionFile(dir, nil, 0)
	store.Path = store.Header.ID
	raw := json.RawMessage(`{"role":"assistant","timestamp":42,"extra":{"z":1,"a":2},"type":"metadata","responseId":null,"stopReason":"stop","usage":{"cost":{"total":5,"cacheWrite":4,"cacheRead":3,"output":2,"input":1},"totalTokens":10,"cacheWrite":4,"cacheRead":3,"output":2,"input":1},"model":"m","provider":"p","api":"openai-completions","content":[{"type":"text","extraBlock":true,"text":"hello"}]}`)
	changed, err := ApplyEditedContext(store, []json.RawMessage{raw}, nil, time.UnixMilli(42), nil)
	if err != nil || !changed {
		t.Fatalf("context edit: changed=%v err=%v", changed, err)
	}
	db, err := core.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	lines, _, err := db.Lines(context.Background(), store.Path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 {
		t.Fatalf("expected compaction and message: %q", lines)
	}
	var row struct {
		Type    string          `json:"type"`
		Message json.RawMessage `json:"message"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &row); err != nil {
		t.Fatal(err)
	}
	want := `{"role":"assistant","content":[{"type":"text","text":"hello","extraBlock":true}],"api":"openai-completions","provider":"p","model":"m","usage":{"input":1,"output":2,"cacheRead":3,"cacheWrite":4,"totalTokens":10,"cost":{"input":1,"output":2,"cacheRead":3,"cacheWrite":4,"total":5}},"stopReason":"stop","timestamp":42,"extra":{"z":1,"a":2},"type":"metadata"}`
	if row.Type != "message" || string(row.Message) != want {
		t.Fatalf("persisted assistant message:\n got: %s\nwant: %s", row.Message, want)
	}
}
