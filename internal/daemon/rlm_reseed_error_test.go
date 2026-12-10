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
	badHome := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(badHome, nil, 0600); err != nil {
		t.Fatal(err)
	}
	ledger.agentDir = badHome
	host := NewSupervisorChildSessions(nil, "", "parent", "token")
	host.SetIdentity(ParentIdentity{SessionFile: &parent})
	if err := host.ReseedFromLedger(ledger); err == nil {
		t.Fatal("reseed silently discarded ledger read failure")
	}
}
