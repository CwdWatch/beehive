package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHarnessEntriesUsesSessionLogLocation(t *testing.T) {
	root := t.TempDir()
	agent := filepath.Join(root, "agent")
	log := filepath.Join(root, "custom", "sessions", "session.jsonl")
	store := filepath.Join(root, "custom", "session-artifacts", "session", "harness")
	if err := os.MkdirAll(store, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store, "harness_state.json"), []byte(`{"entries":{"memory":{"one":{"id":"one","kind":"memory","title":"Fixture title","content":"Fixture content"}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	rows, err := NewCliClientSettings(root, agent).HarnessEntries(&log)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0]["id"] != "one" || rows[0]["scope"] != "local" {
		t.Fatalf("rows = %#v", rows)
	}
}
