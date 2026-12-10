package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/db"
)

func TestFailedAutomaticResumeSurvivesWorkerRestart(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	path := filepath.Join(dir, "recovery.jsonl")
	sessionPath := "fixture"
	transcripts, err := core.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Create(context.Background(), sessionPath, `{"type":"session","version":3,"id":"fixture","cwd":"/","timestamp":"t"}`); err != nil {
		t.Fatal(err)
	}
	config := WorkerConfig{AgentDir: dir, ActiveSessionID: "active", RecoveryJournalPath: path}
	first := NewWorker(config, nil)
	setCreatedForTest(first)
	first.Core.QueuedInputSuspended = true
	store, err := OpenSessionFile(sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	first.Core.Store = store
	database, err := db.OpenHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	first.mailbox, err = core.OpenMailboxDB(database, sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	item := QueuedItem{Message: "pending", QueueVisible: true, Priority: PriorityHuman, Policy: TurnQueued}
	if _, err := first.acceptQueueInputLocked(&item, LaneFollowUp); err != nil {
		t.Fatal(err)
	}
	first.Core.setQueue(LaneFollowUp, []QueuedItem{item})
	journal, err := first.recoveryJournalLocked()
	if err != nil {
		t.Fatal(err)
	}
	first.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: "queue_suspended"})
	journal.home = filepath.Join(dir, "missing", "file")
	if err := os.WriteFile(filepath.Join(dir, "missing"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	first.resumeQueuedInput()
	if !first.Core.QueuedInputSuspended {
		t.Fatal("failed automatic resume cleared suspension")
	}
	select {
	case <-first.Work:
		t.Fatal("failed automatic resume woke pickup")
	default:
	}
	journal.home = dir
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
	reopened, err := OpenWorkerRecoveryJournal(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got := reopened.latest["active"].QueueSuspended; got == nil || *got {
		t.Fatal("resume did not persist")
	}
}
