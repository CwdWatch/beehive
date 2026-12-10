package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestAtomicWriteTruncatesStaleTempFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	temp := fmt.Sprintf("%s.tmp%d", path, os.Getpid())
	if err := os.WriteFile(temp, []byte("old incomplete bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(path, []byte("complete")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "complete" {
		t.Fatalf("content=%q", data)
	}
}

func TestBuildIndexRetainsExplicitEmptyLabel(t *testing.T) {
	manager := &SessionManager{fileEntries: []types.FileEntry{{
		Type: "label", ID: "label-row", Timestamp: "2025-01-01T00:00:00Z",
		Fields: types.OrderedObject{Values: map[string]json.RawMessage{
			"targetId": json.RawMessage(`"target"`), "label": json.RawMessage(`""`),
		}},
	}}}
	manager.buildIndex()
	label, ok := manager.labelsByID["target"]
	if !ok || label != "" {
		t.Fatalf("empty label was not retained: value=%q present=%v", label, ok)
	}
	if manager.labelTimestampsByID["target"] != "2025-01-01T00:00:00Z" {
		t.Fatalf("label timestamp=%q", manager.labelTimestampsByID["target"])
	}
}
