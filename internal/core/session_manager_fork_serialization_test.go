package core

import (
	"context"
	"path/filepath"
	"testing"
)

// The rows follow bh-types/src/session.rs and ai/mod.rs serde field layouts.
// Forking creates a new header, but must carry the full branch into its rewrite.
func TestForkRewritesSourceDerivedSessionRowsWithoutLosingUnknownFieldsOrIntegers(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	source := filepath.Join(dir, "source.jsonl")
	header := `{"type":"session","version":3,"id":"source","timestamp":"2026-01-01T00:00:00Z","cwd":"/fixture","futureHeader":{"n":9007199254740993}}`
	rows := []string{
		`{"type":"message","message":{"role":"user","content":"hello","timestamp":9007199254740993,"futureMessage":{"n":18446744073709551615}},"id":"m1","parentId":null,"timestamp":"2026-01-01T00:00:01Z","futureEntry":{"n":9007199254740993}}`,
		`{"type":"compaction","summary":"summary","firstKeptEntryId":"m1","tokensBefore":9007199254740993,"details":{"n":18446744073709551615},"id":"c1","parentId":"m1","timestamp":"2026-01-01T00:00:02Z","futureEntry":{"n":9007199254740993}}`,
	}
	store, err := DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Replace(context.Background(), "source", header, rows); err != nil {
		t.Fatal(err)
	}
	fork, err := ForkFrom(source, dir, filepath.Join(dir, "fork"))
	if err != nil {
		t.Fatal(err)
	}
	lines, _, err := store.Lines(context.Background(), fork.SessionID(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != len(rows) {
		t.Fatalf("fork rows: %v", lines)
	}
	for i, want := range rows {
		if lines[i] != want {
			t.Errorf("row %d\n got: %s\nwant: %s", i, lines[i], want)
		}
	}
}
