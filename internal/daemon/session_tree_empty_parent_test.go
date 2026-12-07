package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

// Rust create_branched_file uses Some("") for the path tail, not None.
func TestForkCarriesLabelWithEmptyIDParent(t *testing.T) {
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "source.jsonl")
	data := `{"type":"session","version":3,"id":"source","timestamp":"t","cwd":"/"}` + "\n" +
		`{"type":"message","id":"root","timestamp":"t","message":{"role":"user","content":"root"}}` + "\n" +
		`{"type":"message","id":"","parentId":"root","timestamp":"t","message":{"role":"user","content":"tail"}}` + "\n" +
		`{"type":"label","id":"label","parentId":"","timestamp":"label-time","targetId":"root","label":"marked"}` + "\n"
	if err := os.WriteFile(sourcePath, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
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
