package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestWindowHydrationRetainsPendingEmptyID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	data := `{"type":"session","id":"s","version":3,"cwd":"/tmp","timestamp":"2026-01-01T00:00:00Z"}
{"type":"custom","id":"parent","parentId":null,"customType":"test"}
`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	window, err := openWindow(t, path)
	if err != nil || window == nil {
		t.Fatalf("open window: %v", err)
	}
	var pending types.FileEntry
	if err := json.Unmarshal([]byte(`{"type":"custom","id":"","parentId":"parent","customType":"test"}`), &pending); err != nil {
		t.Fatal(err)
	}
	leaf := ""
	manager := SessionManager{window: window, fileEntries: []types.FileEntry{pending}, leafID: &leaf}
	if err := manager.EnsureFullHistory(); err != nil {
		t.Fatal(err)
	}
	got := manager.GetEntryByID("")
	if got == nil || got.ParentID == nil || *got.ParentID != "parent" || manager.GetLeafID() == nil || *manager.GetLeafID() != "" {
		t.Fatalf("hydrated empty leaf = %#v, selected = %v", got, manager.GetLeafID())
	}
}
