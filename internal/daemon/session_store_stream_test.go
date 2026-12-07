package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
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

// Exercise the same persisted ancestry through full and windowed fork selection.
func TestForkPathMatchesFullStoreAcrossBranchAndCompaction(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "source.jsonl")
	body := `{"type":"session","version":3,"id":"source","timestamp":"2026-01-01T00:00:00Z","cwd":"/"}` + "\n" +
		`{"type":"message","id":"root","parentId":null,"timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":"root"}}` + "\n" +
		`{"type":"message","id":"abandoned","parentId":"root","timestamp":"2026-01-01T00:00:01Z","message":{"role":"assistant","content":"other branch"}}` + "\n" +
		`{"type":"compaction","id":"compact","parentId":"root","timestamp":"2026-01-01T00:00:02Z","summary":"earlier work","firstKeptEntryId":"root","tokensBefore":100}` + "\n" +
		`{"type":"message","id":"target","parentId":"compact","timestamp":"2026-01-01T00:00:03Z","message":{"role":"user","content":"continue"}}` + "\n" +
		`{"type":"message","id":"later","parentId":"target","timestamp":"2026-01-01T00:00:04Z","message":{"role":"assistant","content":"later"}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	full, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	window, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	window.SetWindowView(SessionWindowView{LoadedEntries: len(window.Entries), RetainedIDs: map[string]bool{"later": true}})
	t.Cleanup(window.ClearWindowView)
	for _, tc := range []struct {
		position string
		ids      []string
		text     *string
	}{
		{"at", []string{"root", "compact", "target"}, nil},
		{"before", []string{"root", "compact"}, new("continue")},
	} {
		t.Run(tc.position, func(t *testing.T) {
			want, wantText, err := PrepareSessionFork(full, "target", tc.position, dir)
			if err != nil {
				t.Fatal(err)
			}
			got, gotText, err := PrepareSessionFork(window, "target", tc.position, dir)
			if err != nil {
				t.Fatal(err)
			}
			ids := make([]string, 0, len(got.Entries))
			for _, entry := range got.Entries {
				ids = append(ids, entry.ID)
			}
			if !reflect.DeepEqual(ids, tc.ids) || !reflect.DeepEqual(got.Entries, want.Entries) || !reflect.DeepEqual(gotText, wantText) || !reflect.DeepEqual(gotText, tc.text) {
				t.Fatalf("streamed fork ids=%v entries=%+v text=%v; full entries=%+v text=%v", ids, got.Entries, gotText, want.Entries, wantText)
			}
		})
	}
}
