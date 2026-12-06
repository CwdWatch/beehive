package daemon

import (
	"encoding/json"
	"testing"
)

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
	if err := source.ReplaceWithBranch(&root); err != nil {
		t.Fatal(err)
	}
	for name, store := range map[string]*SessionFile{"file": fork, "memory": source} {
		if len(store.Entries) != 2 || store.Entries[1].Timestamp != "" {
			t.Errorf("%s: carried entries = %#v; want original empty timestamp", name, store.Entries)
		}
	}
}
