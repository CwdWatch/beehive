package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFlatTreeLabelsEmptyStringIDFromSavedSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	fixture := `{"type":"session","version":3,"id":"session","timestamp":"t","cwd":"/"}
{"type":"message","id":"","parentId":null,"timestamp":"t","message":{"role":"user","content":"hello"}}
{"type":"label","id":"label","parentId":"","timestamp":"label-time","targetId":"","label":"marked"}
{"type":"label","id":"invalid","parentId":"label","timestamp":"later","targetId":null,"label":"ignored"}
`
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var node struct {
		Label     string `json:"label"`
		Timestamp string `json:"labelTimestamp"`
	}
	if err := json.Unmarshal(store.FlatTree()[0], &node); err != nil {
		t.Fatal(err)
	}
	if node.Label != "marked" || node.Timestamp != "label-time" {
		t.Fatalf("node label = %#v, want marked at label-time", node)
	}
}

func TestBranchCarriesLabelTimestampVerbatim(t *testing.T) {
	root := "root"
	source := &SessionFile{Header: SessionHeader{CWD: t.TempDir()}, Entries: []SessionStoreEntry{
		{Type: "message", ID: root, Timestamp: "original"},
		{Type: "label", ID: "label", ParentID: &root, Timestamp: "", Fields: map[string]json.RawMessage{
			"targetId": json.RawMessage(`"root"`), "label": json.RawMessage(`"marked"`),
		}},
	}}
	source.rebuildIndex()
	fork, err := source.CreateBranchedFile(root, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if fork.Header.Version == nil || *fork.Header.Version != 3 {
		t.Fatalf("fork header version = %v, want 3", fork.Header.Version)
	}
	if err := source.ReplaceWithBranch(&root); err != nil {
		t.Fatal(err)
	}
	for name, store := range map[string]*SessionFile{"file": fork, "memory": source} {
		if len(store.Entries) != 2 || store.Entries[1].Timestamp != "" {
			t.Errorf("%s: carried entries = %#v; want original empty timestamp", name, store.Entries)
			continue
		}
		encoded, err := json.Marshal(store.Entries[1])
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(encoded), `"targetId":"root","label":"marked"`) {
			t.Errorf("%s: carried label field order: %s", name, encoded)
		}
	}
}
