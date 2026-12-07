package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestApplyEditedContextPersistsTypedToolResultMessage(t *testing.T) {
	dir := t.TempDir()
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "session.jsonl")
	raw := json.RawMessage(`{"role":"toolResult","timestamp":42,"extra":{"z":1,"a":2},"type":"metadata","details":null,"isError":false,"content":[{"type":"text","extraBlock":{"z":1,"a":2},"textSignature":null,"text":"hello"},{"type":"unknown","z":1,"a":2}],"toolName":"","toolCallId":"call-1"}`)
	changed, err := ApplyEditedContext(store, []json.RawMessage{raw}, nil, time.UnixMilli(42), nil)
	if err != nil || !changed {
		t.Fatalf("context edit: changed=%v err=%v", changed, err)
	}
	data, err := os.ReadFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected header, compaction, message: %q", data)
	}
	var row struct {
		Type    string          `json:"type"`
		Message json.RawMessage `json:"message"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &row); err != nil {
		t.Fatal(err)
	}
	// bh-types' serde ToolResultMessage and UserContentBlock serialization order.
	want := `{"role":"toolResult","toolCallId":"call-1","content":[{"text":"hello","extraBlock":{"z":1,"a":2},"type":"text"},{"type":"unknown","z":1,"a":2}],"isError":false,"timestamp":42,"extra":{"z":1,"a":2},"type":"metadata"}`
	if row.Type != "message" || string(row.Message) != want {
		t.Fatalf("persisted toolResult message:\n got: %s\nwant: %s", row.Message, want)
	}
}
