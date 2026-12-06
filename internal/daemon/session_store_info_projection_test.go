package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSessionInfoIgnoresUnrelatedCustomType(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	rows := `{"type":"session","id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n" +
		`{"type":"message","id":"m","timestamp":"t","customType":42,"message":{"role":"user","timestamp":1,"content":"hello"}}` + "\n"
	if err := os.WriteFile(path, []byte(rows), 0600); err != nil {
		t.Fatal(err)
	}
	got, ok := ReadSessionInfo(path)
	if !ok || got.MessageCount != 1 || got.FirstMessage != "hello" || got.Modified != "1970-01-01T00:00:00.001Z" {
		t.Fatalf("info = %#v, ok = %v", got, ok)
	}
}
