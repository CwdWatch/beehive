package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSavedRenameNormalizesTypedGitHeader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	header := `{"type":"session","id":"fixture","timestamp":"t","cwd":"/work","git":{"branch":"main","Branch":false,"unknown":true,"commit":null,"repoUrl":"repo"}}`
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
	want := `{"type":"session","id":"fixture","timestamp":"t","cwd":"/work","git":{"repoUrl":"repo","branch":"main"}}`
	if got != want {
		t.Fatalf("header = %s, want %s", got, want)
	}
}
