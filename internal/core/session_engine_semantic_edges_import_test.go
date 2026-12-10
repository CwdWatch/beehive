package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

func TestSemanticEdgeImportIdempotent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	path := filepath.Join(home, "session-artifacts", "one", SemanticEdgesLedgerFilename)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	data := []byte("{\"type\":\"request_finished\",\"request_id\":\"r\"}\n{torn")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := importSemanticEdges(context.Background(), home, d); err != nil {
		t.Fatal(err)
	}
	// Simulate a crash after committing but before the old file was moved.
	archived := filepath.Join(db.LegacyDir(home, "semantic_edges"), "session-artifacts", "one", SemanticEdgesLedgerFilename)
	if err := os.Rename(archived, path); err != nil {
		t.Fatal(err)
	}
	if err := importSemanticEdges(context.Background(), home, d); err != nil {
		t.Fatal(err)
	}
	rows, exists, err := ReadSemanticEdgeLedger(path)
	if err != nil || !exists || len(rows) != 1 {
		t.Fatalf("rows=%s exists=%v err=%v", rows, exists, err)
	}
	if _, err := os.Stat(archived); err != nil {
		t.Fatal(err)
	}
}

func TestSemanticEdgeRecorderUsesConfiguredAgentDir(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	home := t.TempDir()
	path := filepath.Join(t.TempDir(), SemanticEdgesLedgerFilename)
	recorder := OpenSemanticEdgeRecorder(SemanticEdgeIdentity{SessionID: "s", LedgerPath: &path, AgentDir: home})
	request := recorder.StartTurnRequest([32]byte{1})
	if request == nil {
		t.Fatal("request not recorded")
	}
	recorder.FinishRequest(*request)
	if got := recorder.LastCommittedRequestID(path); got == nil || *got != *request {
		t.Fatalf("last request = %v, want %s", got, *request)
	}
	rows, _, err := readSemanticEdgeLedger(home, path)
	if err != nil || len(rows) != 3 {
		t.Fatalf("configured database rows = %d, err = %v", len(rows), err)
	}
	rows, _, err = ReadSemanticEdgeLedger(path)
	if err != nil || len(rows) != 0 {
		t.Fatalf("default database rows = %d, err = %v", len(rows), err)
	}
}
