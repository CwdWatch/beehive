package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowedJSONLExportEmptyIDAncestry(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.jsonl")
	data := `{"type":"session","version":3,"id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/"}` + "\n" +
		`{"type":"message","id":"root","parentId":null,"timestamp":"t","message":{"role":"user","content":"root"}}` + "\n" +
		`{"type":"message","id":"","parentId":"root","timestamp":"t","message":{"role":"assistant","content":"empty"}}` + "\n" +
		`{"type":"message","id":"tail","parentId":"","timestamp":"t","message":{"role":"user","content":"tail"}}` + "\n"
	if err := os.WriteFile(source, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSessionFile(source)
	if err != nil {
		t.Fatal(err)
	}
	store.SetWindowView(SessionWindowView{LoadedEntries: len(store.Entries)})
	t.Cleanup(store.ClearWindowView)
	for _, leaf := range []string{"", "tail"} {
		if err := store.BranchTo(&leaf); err != nil {
			t.Fatal(err)
		}
		snap, err := snapshotJSONLExport(store)
		if err != nil {
			t.Fatal(err)
		}
		dest := filepath.Join(dir, "out.jsonl")
		if _, err := writeJSONLExport(snap, dir, &dest); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(dest)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(got)), "\n")
		want := strings.Split(strings.TrimSpace(data), "\n")[1:]
		if leaf == "" {
			want = want[:2]
		}
		if strings.Join(lines[1:], "\n") != strings.Join(want, "\n") {
			t.Fatalf("leaf %q: got %s; want %v", leaf, got, want)
		}
	}
}
