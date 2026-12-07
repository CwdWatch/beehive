package daemon

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestOpenSessionFileSkipsNullEntryTimestamp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	data := `{"type":"session","id":"history","timestamp":"t","cwd":"/work"}` + "\n" +
		`{"type":"message","id":"valid","timestamp":"","message":{"role":"user","content":"kept"}}` + "\n" +
		`{"type":"message","id":"invalid","parentId":"valid","timestamp":null,"message":{"role":"user","content":"skipped"}}` + "\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := store.SessionMessages(0, 10, func(string) bool { return true })
	if got.Total != 1 || len(got.Rows) != 1 || got.Rows[0].ID != "valid" {
		t.Fatalf("history = %#v", got)
	}
}

func TestWindowedAndFullReadRejectNullEntryTimestamp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	data := `{"type":"session","version":3,"id":"fixture","timestamp":"t","cwd":"/"}` + "\n" +
		`{"type":"message","id":"good","timestamp":"t","message":{"role":"user","content":"hello"}}` + "\n" +
		`{"type":"message","id":"bad","parentId":"good","timestamp":null,"message":{"role":"user","content":"bad"}}` + "\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	full, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	window, err := OpenSessionFileWindowed(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(window.ClearWindowView)
	if len(full.Entries) != 1 || full.LeafID != "good" {
		t.Fatalf("full entries=%+v leaf=%q", full.Entries, full.LeafID)
	}
	if !reflect.DeepEqual(window.Entries, full.Entries) || window.LeafID != full.LeafID || window.MessageCount() != full.MessageCount() {
		t.Fatalf("window entries=%+v leaf=%q count=%d; full entries=%+v leaf=%q count=%d", window.Entries, window.LeafID, window.MessageCount(), full.Entries, full.LeafID, full.MessageCount())
	}
}
