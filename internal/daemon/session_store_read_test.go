package daemon

import (
	"os"
	"path/filepath"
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
