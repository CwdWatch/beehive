package core

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestSemanticCompactionCommitsResolvedSlicesInOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), SemanticEdgesLedgerFilename)
	recorder := OpenSemanticEdgeRecorder(SemanticEdgeIdentity{SessionID: "session", LedgerPath: &path})
	compaction := recorder.BeginCompaction()
	first := compaction.StartSlice("session")
	second := compaction.StartSlice("session")
	if first == "" || second == "" {
		t.Fatal("summary slice ids were not recorded")
	}
	compaction.SliceResolved(first)
	compaction.Commit()
	compaction.Fail()

	rows, _, err := ReadSemanticEdgeLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	var events []SemanticEdgeLedgerEvent
	for _, row := range rows {
		var event SemanticEdgeLedgerEvent
		if err := json.Unmarshal(row, &event); err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	wantTypes := []string{"session_registered", "compaction_begun", "request_started", "request_started", "request_finished", "request_finished", "compaction_finished"}
	if len(events) != len(wantTypes) {
		t.Fatalf("event count = %d, want %d", len(events), len(wantTypes))
	}
	for i, want := range wantTypes {
		if events[i].Type != want {
			t.Fatalf("event %d type = %q, want %q", i, events[i].Type, want)
		}
	}
	if events[4].RequestID != second || events[5].RequestID != first {
		t.Fatalf("finished slice order = [%s, %s], want [%s, %s]", events[4].RequestID, events[5].RequestID, second, first)
	}
	if events[6].Status != CompactionCompleted {
		t.Fatalf("compaction status = %q, want completed", events[6].Status)
	}
}
