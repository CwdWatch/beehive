package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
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

func TestEditedBranchSummaryReapplyIgnoresDroppedFields(t *testing.T) {
	dir := t.TempDir()
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "session.jsonl")
	original := json.RawMessage(`{"role":"branchSummary","timestamp":42,"extra":true,"fromId":"f","summary":"S"}`)
	changed, err := ApplyEditedContext(store, []json.RawMessage{original}, nil, time.UnixMilli(42), nil)
	if err != nil || !changed {
		t.Fatalf("first: changed=%v err=%v", changed, err)
	}
	built := core.BuildSessionContext(store.BranchFileEntries(), nil)
	if len(built.Messages) != 1 {
		t.Fatalf("context: %+v", built.Messages)
	}
	canonical := built.Messages[0].Raw
	before := len(store.Branch())
	changed, err = ApplyEditedContext(store, []json.RawMessage{original}, []json.RawMessage{canonical}, time.UnixMilli(42), nil)
	if err != nil || changed || len(store.Branch()) != before {
		t.Fatalf("reapply: changed=%v err=%v entries before=%d after=%d", changed, err, before, len(store.Branch()))
	}
	changed, err = ApplyEditedContext(store, []json.RawMessage{json.RawMessage(`{"role":"branchSummary","timestamp":42,"fromId":"f","summary":"different"}`)}, []json.RawMessage{canonical}, time.UnixMilli(42), nil)
	if err != nil || !changed {
		t.Fatalf("known edit: changed=%v err=%v", changed, err)
	}
}
