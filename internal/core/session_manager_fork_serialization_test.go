package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The rows follow bh-types/src/session.rs and ai/mod.rs serde field layouts.
// Forking creates a new header, but must carry the full branch into its rewrite.
func TestForkRewritesSourceDerivedSessionRowsWithoutLosingUnknownFieldsOrIntegers(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.jsonl")
	header := `{"type":"session","version":3,"id":"source","timestamp":"2026-01-01T00:00:00Z","cwd":"/fixture","futureHeader":{"n":9007199254740993}}`
	rows := []string{
		`{"type":"message","message":{"role":"user","content":"hello","timestamp":9007199254740993,"futureMessage":{"n":18446744073709551615}},"id":"m1","parentId":null,"timestamp":"2026-01-01T00:00:01Z","futureEntry":{"n":9007199254740993}}`,
		`{"type":"compaction","summary":"summary","firstKeptEntryId":"m1","tokensBefore":9007199254740993,"details":{"n":18446744073709551615},"id":"c1","parentId":"m1","timestamp":"2026-01-01T00:00:02Z","futureEntry":{"n":9007199254740993}}`,
	}
	if err := os.WriteFile(source, []byte(header+"\n"+strings.Join(rows, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fork, err := ForkFrom(source, dir, filepath.Join(dir, "fork"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(fork.SessionFile())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(got)), "\n")
	if len(lines) != len(rows)+1 {
		t.Fatalf("fork rows: %s", got)
	}
	for i, want := range rows {
		if lines[i+1] != want {
			t.Errorf("row %d\n got: %s\nwant: %s", i, lines[i+1], want)
		}
	}
}
