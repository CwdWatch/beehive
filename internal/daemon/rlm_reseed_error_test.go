package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReseedReportsLedgerReadFailure(t *testing.T) {
	dir := t.TempDir()
	parent := filepath.Join(dir, "parent.jsonl")
	ledger := NewRLMChildLedger(dir, dir)
	if err := os.MkdirAll(ledger.path, 0700); err != nil {
		t.Fatal(err)
	}
	host := NewSupervisorChildSessions(nil, "", "parent", "token")
	host.SetIdentity(ParentIdentity{SessionFile: &parent})
	if err := host.ReseedFromLedger(ledger); err == nil {
		t.Fatal("reseed silently discarded ledger read failure")
	}
}
