package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionDataFromFilePreservesOrderedWireEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	body := `{"type":"session","id":"s","cwd":"/work"}` + "\n" + `{"type":"message","id":"e1","message":{"role":"user","content":"hello"}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := SessionDataFromFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data.Header) != `{"type":"session","id":"s","cwd":"/work"}` || len(data.Entries) != 1 || data.LeafID == nil || *data.LeafID != "e1" {
		t.Fatalf("data: %#v", data)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"header":{"type":"session","id":"s","cwd":"/work"}`) {
		t.Fatalf("wire ordering: %s", raw)
	}
	if !strings.Contains(string(raw), `"entries":[{"type":"message","id":"e1","message":{"role":"user","content":"hello"}}]`) {
		t.Fatalf("entry wire ordering: %s", raw)
	}
}
