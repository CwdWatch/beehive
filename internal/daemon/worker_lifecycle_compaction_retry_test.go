package daemon

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestCompactionWaitFailureCanRetryAndResumeQueue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery.jsonl")
	base, err := NewScriptedEngine(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	engine := &compactionOutcomeEngineForTest{ScriptedEngine: base, outcome: CompactionOutcome{Kind: "skipped"}}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: path}, engine)
	setCreatedForTest(w)
	w.Core.Busy = true
	w.Core.setQueue(LaneFollowUp, []QueuedItem{{Message: "pending", QueueVisible: true}})
	w.recoveryMu.Lock()
	_, err = w.recoveryJournalLocked()
	w.recoveryMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if response := w.HandleCompaction(ctx, json.RawMessage(`{}`)); response.Success {
		t.Fatal("cancelled wait succeeded")
	}
	if !w.Core.QueuedInputSuspended {
		t.Fatal("failed wait did not suspend queue")
	}
	w.Core.Busy = false
	if response := w.HandleCompaction(context.Background(), json.RawMessage(`{}`)); response.Success {
		t.Fatal("skipped compaction succeeded")
	}
	w.resumeQueuedInput()
	if w.Core.QueuedInputSuspended {
		t.Fatal("queue remained suspended after resume")
	}
	if err := w.closeRecoveryJournal(); err != nil {
		t.Fatal(err)
	}
	j, err := OpenWorkerRecoveryJournal(testJournalHome(t), path)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if got := j.latest["active"].QueueSuspended; got == nil || *got {
		t.Fatal("resume did not persist")
	}
}

func TestCompletedExternalCompactionResumesPendingInput(t *testing.T) {
	base, err := NewScriptedEngine(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	engine := &compactionOutcomeEngineForTest{ScriptedEngine: base, outcome: CompactionOutcome{Kind: "skipped", Message: "nothing to compact"}}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
	setCreatedForTest(w)
	w.Core.setQueue(LaneFollowUp, []QueuedItem{{Message: "pending", QueueVisible: true}})
	w.HandleCompaction(context.Background(), json.RawMessage(`{}`))
	if w.Core.QueuedInputSuspended {
		t.Fatal("completed compaction left pending input suspended")
	}
}
