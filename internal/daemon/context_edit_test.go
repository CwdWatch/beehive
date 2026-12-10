package daemon

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// ApplyEditedContext validates, appends a compaction cut and edited messages, then rebuilds the live context.
func ApplyEditedContext(store *SessionFile, messages []json.RawMessage, current []json.RawMessage, now time.Time, rebuild func([]SessionStoreEntry) error) (bool, error) {
	parsed, err := parseEditedContext(messages)
	if err != nil {
		return false, err
	}
	return applyEditedContext(store, messages, parsed, current, now, rebuild)
}

func TestApplyEditedContextKeepsExactNumbersInMemory(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	current := json.RawMessage(`{"role":"custom","customType":"record","content":"sample","display":true,"details":{"recordId":9007199254740992},"timestamp":42}`)
	edited := json.RawMessage(`{"role":"custom","customType":"record","content":"sample","display":true,"details":{"recordId":9007199254740993},"timestamp":42}`)
	store.AppendMessage(current, "2026-01-01T00:00:00.000Z")
	changed, err := ApplyEditedContext(store, []json.RawMessage{edited}, []json.RawMessage{current}, time.UnixMilli(42), nil)
	if err != nil || !changed {
		t.Fatalf("context edit: changed=%v, err=%v", changed, err)
	}
	branch := store.Branch()
	if row := branch[len(branch)-1]; row.Type != "message" || string(row.Fields["message"]) != string(edited) {
		t.Fatalf("edited message not stored exactly: %+v", row)
	}
}

func TestApplyEditedContextPreservesEpochSummaryTimestamp(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	summary := json.RawMessage(`{"role":"compactionSummary","summary":"earlier context","tokensBefore":22,"timestamp":0}`)
	if _, err := ApplyEditedContext(store, []json.RawMessage{summary}, nil, time.UnixMilli(42), nil); err != nil {
		t.Fatal(err)
	}
	if got := store.Branch()[0].Timestamp; got != "1970-01-01T00:00:00.000Z" {
		t.Fatalf("summary timestamp: %s", got)
	}
}

func TestContextMessageDefaultsPreserveFieldOrderAndToolState(t *testing.T) {
	raw := json.RawMessage(`{"role":"assistant","content":[{"type":"toolCall"}],"custom":"kept"}`)
	got := string(ContextMessageDefaults(raw, map[string]any{"api": "openai-completions", "provider": "openai", "id": "gpt-test"}, 42))
	if !strings.HasPrefix(got, `{"role":"assistant","content":[{"type":"toolCall"}],"custom":"kept","timestamp":42`) {
		t.Fatalf("existing fields/order changed: %s", got)
	}
	var value map[string]any
	if err := json.Unmarshal([]byte(got), &value); err != nil {
		t.Fatal(err)
	}
	if value["stopReason"] != "toolUse" || value["model"] != "gpt-test" {
		t.Fatalf("defaults: %#v", value)
	}
}
