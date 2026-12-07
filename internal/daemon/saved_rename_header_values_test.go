package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSavedRenameCanonicalizesFlattenedHeaderValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	header := `{"type":"session","id":"fixture","timestamp":"t","cwd":"/work","future":{"count":1e0,"nested":[-0,2.00]}}`
	if err := os.WriteFile(path, []byte(header+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := AppendSavedSessionName(path, "renamed"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got, _, _ := strings.Cut(string(data), "\n")
	want := `{"type":"session","id":"fixture","timestamp":"t","cwd":"/work","future":{"count":1.0,"nested":[-0.0,2.0]}}`
	if got != want {
		t.Fatalf("header = %s, want %s", got, want)
	}
}
