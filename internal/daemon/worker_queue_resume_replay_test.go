package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestFailedAutomaticResumeSurvivesWorkerRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "recovery.jsonl")
	sessionPath := filepath.Join(dir, "session.jsonl")
	if err := os.WriteFile(sessionPath, []byte(`{"type":"session","version":3,"id":"fixture","cwd":"/","timestamp":"t"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	config := WorkerConfig{AgentDir: dir, ActiveSessionID: "active", RecoveryJournalPath: path}
	first := NewWorker(config, nil)
	setCreatedForTest(first)
	first.Core.QueuedInputSuspended = true
	first.Core.setQueue(LaneFollowUp, []QueuedItem{{Message: "pending", QueueVisible: true, Priority: PriorityHuman, Policy: TurnQueued}})
	journal, err := first.recoveryJournalLocked()
	if err != nil {
		t.Fatal(err)
	}
	first.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: "queue_suspended"})
	journal.path = dir // A directory cannot be opened for append.
	first.resumeQueuedInput()
	if !first.Core.QueuedInputSuspended {
		t.Fatal("failed automatic resume cleared suspension")
	}
	select {
	case <-first.Work:
		t.Fatal("failed automatic resume woke pickup")
	default:
	}
	journal.path = path
	if err := first.closeRecoveryJournal(); err != nil {
		t.Fatal(err)
	}

	restarted := NewWorker(config, reopenFixtureEngine{})
	// Worker connection startup opens the journal before accepting create.
	if _, err := restarted.recoveryJournalLocked(); err != nil {
		t.Fatal(err)
	}
	restarted.recoveryJournalReady = true
	payload, err := json.Marshal(map[string]string{"cwd": dir, "sessionPath": sessionPath})
	if err != nil {
		t.Fatal(err)
	}
	if reply := restarted.HandleCreate(context.Background(), payload); !reply.Success {
		t.Fatalf("restart: %+v", reply)
	}
	t.Cleanup(restarted.sessionLease.Release)
	t.Cleanup(restarted.Core.Store.ClearWindowView)
	t.Cleanup(func() { _ = restarted.closeRecoveryJournal() })
	if !restarted.Core.QueuedInputSuspended || len(restarted.Core.followUpItems()) != 1 || restarted.Core.followUpItems()[0].Message != "pending" {
		t.Fatalf("restarted queue: %+v", restarted.Core)
	}
	select {
	case <-restarted.Work: // Discard create notification.
	default:
	}
	if reply := restarted.HandleResumeQueue(); !reply.Success {
		t.Fatalf("explicit resume: %+v", reply)
	}
	select {
	case <-restarted.Work:
	default:
		t.Fatal("explicit resume did not wake pickup")
	}
	if err := restarted.closeRecoveryJournal(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenWorkerRecoveryJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	_, follow, suspended, err := restoreQueueSnapshot(reopened, "active")
	if err != nil || suspended || len(follow) != 1 || follow[0].Message != "pending" {
		t.Fatalf("resumed recovery: follow=%+v suspended=%v err=%v", follow, suspended, err)
	}
}
