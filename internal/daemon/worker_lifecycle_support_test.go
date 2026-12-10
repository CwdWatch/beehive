package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestOutstandingBackgroundJobsDoesNotWaitForBusySessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	worker.mutateCoreForTest(t, func(c *SessionCore) {
		c.setQueue(LaneSteering, []QueuedItem{{CustomMessage: mustJSON(map[string]any{"customType": core.ASYNC_BASH_COMPLETION_CUSTOM_TYPE})}})
	})
	done := make(chan uint64, 1)
	release := worker.holdSessionLoopForTest(t)
	go func() { done <- worker.OutstandingBackgroundJobs() }()
	var count uint64
	var early bool
	select {
	case count = <-done:
		early = true
	case <-time.After(2 * time.Second):
	}
	release()
	if !early {
		<-done
		t.Fatal("background job count waited for busy session loop")
	}
	if count != 1 {
		t.Fatalf("background jobs = %d", count)
	}
}

func TestResumeQueuedInputWaitsForSessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	worker.mutateCoreForTest(t, func(c *SessionCore) {
		c.QueuedInputSuspended = true
	})
	ctx, cancel := context.WithCancel(context.Background())
	loop := newSessionLoop(ctx, worker.Core)
	worker.sessionMu.Lock()
	worker.sessionLoop, worker.sessionRefs = loop, 1
	worker.sessionMu.Unlock()
	entered, unblock := make(chan struct{}), make(chan struct{})
	barrier := make(chan error, 1)
	go func() {
		barrier <- loop.Do(context.Background(), func(*SessionCore) error { close(entered); <-unblock; return nil })
	}()
	<-entered
	done := make(chan struct{})
	go func() { worker.resumeQueuedInput(); close(done) }()
	var early bool
	select {
	case <-done:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	if !early {
		<-done
	}
	cancel()
	<-loop.stopped
	if early {
		t.Fatal("queue resume bypassed the session loop")
	}
	if loop.Snapshot().QueuedInputSuspended {
		t.Fatal("queue remains suspended")
	}
}

func TestKillMutationWaitsForSessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, &ScriptedEngine{})
	setCreatedForTest(worker)
	ctx, cancel := context.WithCancel(context.Background())
	loop := newSessionLoop(ctx, worker.Core)
	worker.sessionMu.Lock()
	worker.sessionLoop, worker.sessionRefs = loop, 1
	worker.sessionMu.Unlock()
	entered, unblock := make(chan struct{}), make(chan struct{})
	barrier := make(chan error, 1)
	go func() {
		barrier <- loop.Do(context.Background(), func(*SessionCore) error { close(entered); <-unblock; return nil })
	}()
	<-entered
	done := make(chan DaemonResponse, 1)
	go func() {
		done <- worker.HandleKill(context.Background(), json.RawMessage(`{"rlmCloseReason":"shutdown"}`))
	}()
	var early bool
	var response DaemonResponse
	select {
	case response = <-done:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	if !early {
		response = <-done
	}
	cancel()
	<-loop.stopped
	if early {
		t.Fatal("kill bypassed the session loop")
	}
	if !response.Success {
		t.Fatalf("kill: %v", responseError(response))
	}
}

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
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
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

	// A file cannot serve as the database home, simulating a transient write failure.
	originalHome := journal.home
	badHome := filepath.Join(filepath.Dir(path), "not-a-directory")
	if err := os.WriteFile(badHome, nil, 0600); err != nil {
		t.Fatal(err)
	}
	journal.home = badHome
	w.resumeQueuedInput()
	if !w.Core.QueuedInputSuspended || len(w.Core.followUpItems()) != 1 {
		t.Fatalf("failed checkpoint lost suspension or queued work: %+v", w.Core)
	}
	select {
	case <-w.Work:
		t.Fatal("failed checkpoint woke the queue")
	default:
	}
	journal.home = originalHome
	response := w.HandleResumeQueue()
	if !response.Success || w.Core.QueuedInputSuspended {
		t.Fatalf("retry failed: response=%+v suspended=%v", response, w.Core.QueuedInputSuspended)
	}
	select {
	case <-w.Work:
	default:
		t.Fatal("successful retry did not wake the queue")
	}
	if got := journal.latest["active"].QueueSuspended; got == nil || *got {
		t.Fatal("resume did not persist")
	}
}

func TestWaitForSettledDoesNotWaitForBusySessionLoop(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	release := w.holdSessionLoopForTest(t)
	done := make(chan error, 1)
	go func() { done <- w.WaitForSettled(ctx) }()
	select {
	case err := <-done:
		release()
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		release()
		<-done
		t.Fatal("WaitForSettled waited for busy session loop")
	}
}

func TestWaitForSettledObservesPublishedTransitions(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	w.mutateCoreForTest(t, func(c *SessionCore) {
		c.Busy, c.Compacting = true, true
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- w.WaitForSettled(ctx) }()
	w.mutateCoreForTest(t, func(c *SessionCore) {
		c.Busy = false
	})
	cancelled, stop := context.WithCancel(context.Background())
	stop()
	if err := w.WaitForSettled(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("compacting session returned %v", err)
	}
	w.mutateCoreForTest(t, func(c *SessionCore) {
		c.Compacting = false
	})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
