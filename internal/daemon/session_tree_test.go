package daemon

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBranchCarriesLabelTimestampVerbatim(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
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
