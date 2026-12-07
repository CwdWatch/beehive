package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEditedBranchSummaryPersistenceDropsUnknownFields(t *testing.T) {
	dir := t.TempDir()
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "session.jsonl")
	raw := json.RawMessage(`{"role":"branchSummary","timestamp":42,"extra":true,"fromId":"f","summary":"S"}`)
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
		t.Fatalf("expected three lines: %q", data)
	}
	var row struct {
		Message json.RawMessage `json:"message"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &row); err != nil {
		t.Fatal(err)
	}
	want := `{"role":"branchSummary","summary":"S","fromId":"f","timestamp":42}`
	if string(row.Message) != want {
		t.Fatalf("got %s; want %s", row.Message, want)
	}
}
