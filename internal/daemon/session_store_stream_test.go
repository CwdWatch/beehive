package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestStreamFlatTreePreservesExactScalarNumbers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tree.jsonl")
	body := `{"type":"session","id":"session","timestamp":"2026-01-01T00:00:00Z","cwd":"/"}` + "\n" +
		`{"type":"message","id":"row","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":"text","timestamp":9007199254740993}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	nodes, err := StreamFlatTree(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 {
		t.Fatalf("nodes: %s", nodes)
	}
	var node struct {
		Entry struct {
			Message struct{ Timestamp json.Number }
		}
	}
	if err := json.Unmarshal(nodes[0], &node); err != nil {
		t.Fatal(err)
	}
	if got := node.Entry.Message.Timestamp.String(); got != "9007199254740993" {
		t.Fatalf("streamed timestamp = %q", got)
	}
}

func TestOpenPathToSkipsRowsWithoutLinkType(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	body := `{"type":"session","id":"session"}` + "\n" +
		`{"id":"broken","parentId":null}` + "\n" +
		`{"type":"message","id":"child","parentId":"broken","timestamp":"2026-01-01T00:00:00Z"}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	store := &SessionFile{Path: path}
	got, err := store.openPathTo("broken")
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("invalid link row returned a path: %+v", got)
	}
}
