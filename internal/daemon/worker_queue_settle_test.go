package daemon

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestResumeQueueCheckpointsIdleSuspensionBeforeWake(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery.jsonl")
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: path}, nil)
	w.Core.Created = true
	w.Core.QueuedInputSuspended = true
	w.Core.FollowUp = []QueuedItem{{Message: "parked", QueueVisible: true}}
	w.recoveryMu.Lock()
	_, err := w.recoveryJournalLocked()
	w.recoveryMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	defer w.closeRecoveryJournal()
	w.checkpointQueueRecovery(QueueCheckpoint{Operation: "queue_suspended"})
	if reply := w.DispatchCommand(context.Background(), "resume_queue", nil); !reply.Success {
		t.Fatalf("resume = %+v", reply)
	}
	select {
	case <-w.Work:
	default:
		t.Fatal("resume did not wake the worker")
	}
	if err := w.closeRecoveryJournal(); err != nil {
		t.Fatal(err)
	}
	journal, err := OpenWorkerRecoveryJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	snapshots, err := journal.ReadQueueSnapshots()
	if s, ok := snapshots["active"]; err != nil || !ok || s.Suspended || len(s.FollowUp) != 1 {
		t.Fatalf("resume did not persist the parked queue: %+v, %v", s, err)
	}
}

func TestWorkerSettleCheckpointsDrainedQueue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery.jsonl")
	engine, err := NewScriptedEngine(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: path}, engine)
	w.Core.Created = true
	w.recoveryMu.Lock()
	_, err = w.recoveryJournalLocked()
	w.recoveryMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	defer w.closeRecoveryJournal()
	done := make(chan TurnSettle, 1)
	if err := w.Enqueue(LaneFollowUp, QueuedItem{Message: "once", Policy: TurnDirect, Done: done}); err != nil {
		t.Fatal(err)
	}
	w.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: "follow_up_queued"})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case turn := <-done:
		if turn.acceptedRows != 1 {
			t.Fatalf("prompt was not accepted: %+v", turn)
		}
	case <-ctx.Done():
		t.Fatal("turn did not settle")
	}
	if err := w.closeRecoveryJournal(); err != nil {
		t.Fatal(err)
	}
	journal, err := OpenWorkerRecoveryJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	snapshots, err := journal.ReadQueueSnapshots()
	if err != nil {
		t.Fatal(err)
	}
	if snapshot, ok := snapshots["active"]; !ok || len(snapshot.Steering)+len(snapshot.FollowUp) != 0 {
		t.Fatalf("settled prompt survived in recovery queue: %+v", snapshot)
	}
}
