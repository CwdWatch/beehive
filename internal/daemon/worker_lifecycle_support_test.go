package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestHandleCompactionMapsSkippedOutcome(t *testing.T) {
	engine, err := NewScriptedEngine(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
	setCreatedForTest(worker)
	response := worker.HandleCompaction(context.Background(), json.RawMessage(`{"customInstructions":7,"whenBusy":false}`))
	if response.Success || response.Error == nil {
		t.Fatalf("unexpected compaction response: %#v", response)
	}
	if worker.Core.Compacting || worker.Core.QueuedInputSuspended {
		t.Fatalf("compaction state not settled/preserved: compacting=%v suspended=%v", worker.Core.Compacting, worker.Core.QueuedInputSuspended)
	}
}

type lifecycleChildWaitFake struct {
	*ScriptedEngine
	started chan struct{}
	settled chan struct{}
	running atomic.Bool
}

func (e *lifecycleChildWaitFake) WaitForChildSettle(ctx context.Context) error {
	close(e.started)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-e.settled:
		return nil
	}
}
func (e *lifecycleChildWaitFake) HasRunningSubagents() bool { return e.running.Load() }

func TestWaitUntilQuiescentWaitsForChildSettleThenRechecksIdle(t *testing.T) {
	base, err := NewScriptedEngine(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	children := &lifecycleChildWaitFake{ScriptedEngine: base, started: make(chan struct{}), settled: make(chan struct{})}
	children.running.Store(true)
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, children)
	done := make(chan error, 1)
	go func() { done <- worker.WaitUntilQuiescent(context.Background(), true) }()
	<-children.started
	children.running.Store(false)
	close(children.settled)
	if err := <-done; err != nil {
		t.Fatalf("wait for quiescence: %v", err)
	}
}

func TestAutomaticResumeCheckpointFailureCanBeRetried(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery.jsonl")
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: path}, nil)
	setCreatedForTest(w)
	w.Core.QueuedInputSuspended = true
	w.Core.setQueue(LaneFollowUp, []QueuedItem{{Message: "pending", QueueVisible: true}})
	journal, err := w.recoveryJournalLocked()
	if err != nil {
		t.Fatal(err)
	}
	defer w.closeRecoveryJournal()
	w.checkpointQueueRecovery(QueueCheckpoint{Operation: "queue_suspended"})

	// A directory cannot be opened for append, simulating a transient write failure.
	journal.path = filepath.Dir(path)
	w.resumeQueuedInput()
	if !w.Core.QueuedInputSuspended || len(w.Core.followUpItems()) != 1 {
		t.Fatalf("failed checkpoint lost suspension or queued work: %+v", w.Core)
	}
	select {
	case <-w.Work:
		t.Fatal("failed checkpoint woke the queue")
	default:
	}
	journal.path = path
	response := w.HandleResumeQueue()
	if !response.Success || w.Core.QueuedInputSuspended {
		t.Fatalf("retry failed: response=%+v suspended=%v", response, w.Core.QueuedInputSuspended)
	}
	select {
	case <-w.Work:
	default:
		t.Fatal("successful retry did not wake the queue")
	}
	_, follow, suspended, err := restoreQueueSnapshot(journal, "active")
	if err != nil || suspended || len(follow) != 1 || follow[0].Message != "pending" {
		t.Fatalf("replayed follow=%+v suspended=%v err=%v", follow, suspended, err)
	}
}

func TestWaitForSettledDoesNotWaitForWorkerLock(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	w.lockCore()
	done := make(chan error, 1)
	go func() { done <- w.WaitForSettled(ctx) }()
	select {
	case err := <-done:
		w.unlockCore()
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		w.unlockCore()
		<-done
		t.Fatal("WaitForSettled waited for worker lock")
	}
}

func TestWaitForSettledObservesPublishedTransitions(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	w.lockCore()
	w.Core.Busy, w.Core.Compacting = true, true
	w.unlockCore()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- w.WaitForSettled(ctx) }()
	w.lockCore()
	w.Core.Busy = false
	w.unlockCore()
	cancelled, stop := context.WithCancel(context.Background())
	stop()
	if err := w.WaitForSettled(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("compacting session returned %v", err)
	}
	w.lockCore()
	w.Core.Compacting = false
	w.unlockCore()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
