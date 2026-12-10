package core

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestSemanticEdgeEventJSONMatchesLedgerShape(t *testing.T) {
	event := SemanticEdgeLedgerEvent{Type: semanticEventRequestStarted, RequestID: "request", SessionID: "session"}
	got, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"type":"request_started","request_id":"request","session_id":"session"}`; string(got) != want {
		t.Fatalf("event JSON = %s, want %s", got, want)
	}
	var decoded SemanticEdgeLedgerEvent
	if err := json.Unmarshal(got, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded != event {
		t.Fatalf("decoded event = %+v, want %+v", decoded, event)
	}
}

func TestSemanticEdgeRecorderReusesOnlyBodyIdenticalRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), SemanticEdgesLedgerFilename)
	recorder := OpenSemanticEdgeRecorder(SemanticEdgeIdentity{SessionID: "session", LedgerPath: &path})
	fingerprint := [32]byte{1, 2, 3}
	first := recorder.StartTurnRequest(fingerprint)
	if first == nil {
		t.Fatal("first request id is missing")
	}
	recorder.FailRequest(*first)
	recorder.PrepareTurnRetry()
	second := recorder.StartTurnRequest(fingerprint)
	if second == nil || *second != *first {
		t.Fatalf("identical retry id = %v, want %q", second, *first)
	}
	recorder.FinishRequest(*second)
	if got := lastCommittedRequestID("", path); got == nil || *got != *first {
		t.Fatalf("last committed id = %v, want %q", got, *first)
	}

	reopened := OpenSemanticEdgeRecorder(SemanticEdgeIdentity{SessionID: "session", LedgerPath: &path})
	if got := reopened.LastTurnRequestID(); got == nil || *got != *first {
		t.Fatalf("replayed turn id = %v, want %q", got, *first)
	}
	rows, _, err := ReadSemanticEdgeLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 5 {
		t.Fatalf("ledger rows = %d, want registration + start + fail + retry start + finish", len(rows))
	}
}

func TestSemanticEdgeRecorderDisablesOnCorruptInteriorLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), SemanticEdgesLedgerFilename)
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	d, err := semanticEdgeDB("")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO semantic_edge_events (ledger_path, payload) VALUES (?, ?)`, path, "not-json"); err != nil {
		t.Fatal(err)
	}
	recorder := OpenSemanticEdgeRecorder(SemanticEdgeIdentity{SessionID: "s", LedgerPath: &path})
	if !recorder.IsDisabled() {
		t.Fatal("corrupt ledger should disable recorder")
	}
	if id := recorder.StartTurnRequest([32]byte{}); id != nil {
		t.Fatalf("disabled recorder minted id %q", *id)
	}
}

func TestSemanticEdgeRecorderReplaysCompletedCompaction(t *testing.T) {
	path := filepath.Join(t.TempDir(), SemanticEdgesLedgerFilename)
	recorder := OpenSemanticEdgeRecorder(SemanticEdgeIdentity{SessionID: "session", LedgerPath: &path})
	compaction := recorder.BeginCompaction()
	compaction.Commit()

	reopened := OpenSemanticEdgeRecorder(SemanticEdgeIdentity{SessionID: "session", LedgerPath: &path})
	if reopened.state.epoch != 1 || len(reopened.state.openCompactions) != 0 {
		t.Fatalf("replayed compaction: epoch = %d, open = %v; want epoch 1 and no open compactions", reopened.state.epoch, reopened.state.openCompactions)
	}
}
