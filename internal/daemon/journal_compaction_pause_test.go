package daemon

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestCompactionResumeSurvivesJournalReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery.jsonl")
	base, err := NewScriptedEngine(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	engine := &compactionOutcomeEngineForTest{ScriptedEngine: base, outcome: CompactionOutcome{Kind: "skipped"}}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: path}, engine)
	setCreatedForTest(w)
	w.Core.setQueue(LaneSteering, []QueuedItem{{Message: "steer", QueueVisible: true}})
	w.recoveryMu.Lock()
	_, err = w.recoveryJournalLocked()
	w.recoveryMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	w.checkpointQueueRecovery(QueueCheckpoint{Operation: "steer_queued"})
	w.HandleCompaction(context.Background(), json.RawMessage(`{}`))
	if err := w.closeRecoveryJournal(); err != nil {
		t.Fatal(err)
	}
	j, err := OpenWorkerRecoveryJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	steering, _, suspended, err := restoreQueueSnapshot(j, "active")
	if err != nil || suspended || len(steering) != 1 || steering[0].Message != "steer" {
		t.Fatalf("replayed steering=%+v suspended=%v err=%v", steering, suspended, err)
	}
}

func TestAutomaticResumeSurvivesJournalReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery.jsonl")
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: path}, nil)
	setCreatedForTest(w)
	w.Core.QueuedInputSuspended = true
	w.Core.setQueue(LaneFollowUp, []QueuedItem{{Message: "pending", QueueVisible: true}})
	w.recoveryMu.Lock()
	_, err := w.recoveryJournalLocked()
	w.recoveryMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	w.checkpointQueueRecovery(QueueCheckpoint{Operation: "queue_suspended"})
	w.resumeQueuedInput()
	if err := w.closeRecoveryJournal(); err != nil {
		t.Fatal(err)
	}
	j, err := OpenWorkerRecoveryJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	_, follow, suspended, err := restoreQueueSnapshot(j, "active")
	if err != nil || suspended || len(follow) != 1 || follow[0].Message != "pending" {
		t.Fatalf("replayed follow=%+v suspended=%v err=%v", follow, suspended, err)
	}
}
