package daemon

import (
	"context"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
	"reflect"
	"testing"
)

func TestOpenAndAppendEmptyEntryID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	path := "history"
	data := `{"type":"session","id":"history","timestamp":"t","cwd":"/work"}` + "\n" +
		`{"type":"message","id":null,"timestamp":"t"}` + "\n" +
		`{"type":"message","timestamp":"t"}` + "\n" +
		`{"type":"message","id":"","timestamp":"t"}` + "\n"
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(data), "\n")
	if err := transcripts.Replace(context.Background(), path, lines[0], lines[1:]); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := store.Branch(); len(got) != 1 || got[0].ID != "" {
		t.Fatalf("initial branch = %#v", got)
	}
	if err := store.BranchTo(nil); err != nil || store.ActiveLeafID() != nil || len(store.Branch()) != 0 {
		t.Fatalf("cleared leaf still has a branch: %v", err)
	}
	empty := ""
	if err := store.BranchTo(&empty); err != nil {
		t.Fatal(err)
	}
	if leaf := store.ActiveLeafID(); leaf == nil || *leaf != "" {
		t.Fatalf("explicit empty leaf = %v", leaf)
	}
	id, err := store.PersistEntry("message", nil, "t")
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := reopened.Branch()
	if len(got) != 2 || got[0].ID != "" || got[1].ID != id || got[1].ParentID == nil || *got[1].ParentID != "" {
		t.Fatalf("reopened branch = %#v", got)
	}
}

func TestOpenSessionFileSkipsNullEntryTimestamp(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	path := "history"
	data := `{"type":"session","id":"history","timestamp":"t","cwd":"/work"}` + "\n" +
		`{"type":"message","id":"valid","timestamp":"","message":{"role":"user","content":"kept"}}` + "\n" +
		`{"type":"message","id":"invalid","parentId":"valid","timestamp":null,"message":{"role":"user","content":"skipped"}}` + "\n"
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(data), "\n")
	if err := transcripts.Replace(context.Background(), path, lines[0], lines[1:]); err != nil {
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
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	path := "fixture"
	data := `{"type":"session","version":3,"id":"fixture","timestamp":"t","cwd":"/"}` + "\n" +
		`{"type":"message","id":"good","timestamp":"t","message":{"role":"user","content":"hello"}}` + "\n" +
		`{"type":"message","id":"bad","parentId":"good","timestamp":null,"message":{"role":"user","content":"bad"}}` + "\n"
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(data), "\n")
	if err := transcripts.Replace(context.Background(), path, lines[0], lines[1:]); err != nil {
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
