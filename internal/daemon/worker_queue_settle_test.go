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
	setCreatedForTest(w)
	w.Core.QueuedInputSuspended = true
	w.Core.setQueue(LaneFollowUp, []QueuedItem{{Message: "parked", QueueVisible: true}})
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

func TestResumeQueuePreservesRecoveryWhenCheckpointIsUnsafe(t *testing.T) {
	for _, tc := range []struct {
		name string
		busy bool
	}{
		{name: "failed idle checkpoint"},
		{name: "active turn", busy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "recovery.jsonl")
			w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: path}, nil)
			setCreatedForTest(w)
			w.Core.QueuedInputSuspended = true
			w.Core.setQueue(LaneFollowUp, []QueuedItem{{Message: "saved admission"}})
			w.recoveryMu.Lock()
			journal, err := w.recoveryJournalLocked()
			w.recoveryMu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			defer w.closeRecoveryJournal()
			w.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: "follow_up_queued"})
			w.Core.Busy = tc.busy
			w.Core.setQueue(LaneFollowUp, []QueuedItem{{Message: "remaining"}})
			// A directory cannot be opened for append. Busy resume must not try.
			journal.path = dir
			reply := w.DispatchCommand(context.Background(), "resume_queue", nil)
			journal.path = path
			if reply.Success != tc.busy || w.Snapshot().QueuedInputSuspended == tc.busy {
				t.Fatalf("resume success=%v, suspended=%v, reply=%+v", reply.Success, w.Snapshot().QueuedInputSuspended, reply)
			}
			if !tc.busy && (reply.Error == nil || *reply.Error != "Could not persist queue resume state") {
				t.Fatalf("unexpected checkpoint error: %+v", reply)
			}
			select {
			case <-w.Work:
				if !tc.busy {
					t.Fatal("failed checkpoint woke pickup")
				}
			default:
				if tc.busy {
					t.Fatal("busy resume did not wake pickup")
				}
			}
			snapshots, err := journal.ReadQueueSnapshots()
			if saved := snapshots["active"]; err != nil || !saved.Suspended || len(saved.FollowUp) != 1 || saved.FollowUp[0].Message != "saved admission" {
				t.Fatalf("saved admission changed: %+v, %v", saved, err)
			}
		})
	}
}

func TestWorkerSettleCheckpointsDrainedQueue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery.jsonl")
	engine, err := NewScriptedEngine(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: path}, engine)
	setCreatedForTest(w)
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
