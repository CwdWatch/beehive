package daemon

import (
	"strings"
	"testing"
)

// Rust create_branched_file uses Some("") for the path tail, not None.
func TestForkCarriesLabelWithEmptyIDParent(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	sourcePath := "source"
	data := `{"type":"session","version":3,"id":"source","timestamp":"t","cwd":"/"}` + "\n" +
		`{"type":"message","id":"root","timestamp":"t","message":{"role":"user","content":"root"}}` + "\n" +
		`{"type":"message","id":"","parentId":"root","timestamp":"t","message":{"role":"user","content":"tail"}}` + "\n" +
		`{"type":"label","id":"label","parentId":"","timestamp":"label-time","targetId":"root","label":"marked"}` + "\n"
	seedTranscriptRows(t, strings.Split(strings.TrimSpace(data), "\n")...)
	source, err := OpenSessionFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	fork, err := source.CreateBranchedFile("", dir)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := OpenSessionFile(fork.Path)
	if err != nil {
		t.Fatal(err)
	}
	empty := ""
	if err := source.ReplaceWithBranch(&empty); err != nil {
		t.Fatal(err)
	}
	for name, store := range map[string]*SessionFile{"saved": saved, "memory": source} {
		if len(store.Entries) != 3 {
			t.Fatalf("%s entries: %#v", name, store.Entries)
		}
		carried := store.Entries[2]
		if carried.Type != "label" || carried.ParentID == nil || *carried.ParentID != "" || carried.Timestamp != "label-time" {
			t.Errorf("%s carried label: %#v", name, carried)
		}
		path, ok := store.BranchPath(carried.ID)
		if !ok || len(path) != 3 || path[0].ID != "root" || path[1].ID != "" {
			t.Errorf("%s branch: %#v, %v", name, path, ok)
		}
	}
}
