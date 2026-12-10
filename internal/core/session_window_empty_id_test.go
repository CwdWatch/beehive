package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestWindowTracksPresentEmptyEntryID(t *testing.T) {
	var entry types.FileEntry
	if err := json.Unmarshal([]byte(`{"type":"custom","id":"","parentId":"previous","customType":"test"}`), &entry); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "session.jsonl")
	fixture := `{"type":"session","id":"s","version":3,"cwd":"/tmp","timestamp":"2026-01-01T00:00:00Z"}
{"type":"custom","id":"previous","parentId":null,"customType":"test"}
`
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	window, err := openWindow(t, path)
	if err != nil || window == nil {
		t.Fatalf("open saved window: %v", err)
	}
	window.AppendEntry(entry)
	if window.LeafID() != "" {
		t.Fatalf("leaf = %q, want present empty ID", window.LeafID())
	}

	walk := backwardWalk{retained: []types.FileEntry{entry}, metadataEntries: []string{`{"type":"child_usage_attributed","targetId":""}`, `{"type":"child_usage_attributed"}`}}
	walk.finalizeRows()
	if len(walk.metadataEntries) != 1 || walk.metadataEntries[0] != `{"type":"child_usage_attributed","targetId":""}` {
		t.Fatalf("metadata = %v", walk.metadataEntries)
	}
}
