package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWindowedSessionRetainsEmptyLeafID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	body := `{"type":"session","id":"s","version":3,"cwd":"/work","timestamp":"2026-01-01T00:00:00Z"}` + "\n" +
		`{"type":"custom","id":"parent","parentId":null,"timestamp":"t","customType":"test"}` + "\n" +
		`{"type":"custom","id":"","parentId":"parent","timestamp":"t","customType":"test"}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"cold", "warm"} {
		store, err := OpenSessionFileWindowed(path)
		if err != nil {
			t.Fatal(err)
		}
		view, ok := store.windowView()
		if !ok || !view.RetainedIDs[""] {
			t.Errorf("%s: empty ID not retained: %+v", phase, view.RetainedIDs)
		}
		if leaf := store.ActiveLeafID(); leaf == nil || *leaf != "" {
			t.Errorf("%s: leaf = %v, want present empty ID", phase, leaf)
		}
		if branch := store.Branch(); len(branch) != 2 || branch[1].ID != "" {
			t.Errorf("%s: branch = %+v", phase, branch)
		}
		store.ClearWindowView()
	}
}
