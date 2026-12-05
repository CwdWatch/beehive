package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRlmLedgerPathKeysCanonicalSessionsDirectory(t *testing.T) {
	root := t.TempDir()
	agentDir := filepath.Join(root, "agent")
	first := filepath.Join(root, "first", "sessions")
	second := filepath.Join(root, "second", "sessions")
	if err := os.MkdirAll(first, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(second, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "sessions-alias")
	if err := os.Symlink(first, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	firstPath := rlmLedgerPath(agentDir, first)
	if got, want := rlmLedgerPath(agentDir, alias), firstPath; got != want {
		t.Fatalf("canonical alias path = %q, want %q", got, want)
	}
	if got := rlmLedgerPath(agentDir, second); got == firstPath {
		t.Fatalf("distinct sessions directories share ledger path %q", got)
	}
}
