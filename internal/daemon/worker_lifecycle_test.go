package daemon

import (
	"context"
	"testing"
	"time"
)

func TestWorkerRequireCreatedRejectsInitializationAndShutdown(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	if err := worker.requireCreated("set_model"); err == nil || err.Error() != "Session is still initializing" {
		t.Fatalf("requireCreated during initialization = %v", err)
	}
	worker.Core.Created = true
	worker.Core.ShutdownRequested = true
	if err := worker.requireCreated("set_model"); err == nil || err.Error() != "Session is shutting down" {
		t.Fatalf("requireCreated during shutdown = %v", err)
	}
}

func TestIdleGateWaitAndLifecycleClassification(t *testing.T) {
	gate := NewIdleGate()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if gate.Wait(ctx) {
		t.Fatal("cancelled wait succeeded")
	}
	gate.SetIdle(true)
	if !gate.Wait(context.Background()) {
		t.Fatal("idle wait failed")
	}
	if activeLifecycle("subagent", true, false) != "live" || activeLifecycle("top-level", true, true) != "live" || activeLifecycle("top-level", true, false) != "draft" {
		t.Fatal("unexpected lifecycle classification")
	}
}

func TestSessionWorkGateWaitsForTurnAndCompaction(t *testing.T) {
	gate := NewSessionWorkGate()
	gate.Set(SessionWorkState{Busy: true, Compacting: true})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan bool, 1)
	go func() { done <- gate.WaitSettled(ctx) }()
	gate.Set(SessionWorkState{Compacting: true})
	select {
	case <-done:
		t.Fatal("wait returned while compaction remained active")
	default:
	}
	gate.Set(SessionWorkState{})
	if !<-done {
		t.Fatal("wait did not settle")
	}
}

func TestSessionWorkIdleMatchesQueueAndPauseRules(t *testing.T) {
	if !(SessionWorkState{}).Idle(0, 0, false) {
		t.Fatal("empty queue is not idle")
	}
	if (SessionWorkState{}).Idle(1, 0, false) {
		t.Fatal("queued work should prevent idle")
	}
	if !(SessionWorkState{}).Idle(1, 0, true) {
		t.Fatal("paused input should permit idle")
	}
	if (SessionWorkState{Busy: true}).Idle(0, 0, true) {
		t.Fatal("busy turn should prevent idle")
	}
}

func TestWorkerWaitForIdleTracksBusyAndQueuedState(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	worker.Core.Busy = true
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- worker.WaitForIdle(ctx) }()
	worker.Mu.Lock()
	worker.Core.Busy = false
	close(worker.stateChanged)
	worker.stateChanged = make(chan struct{})
	worker.Mu.Unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("idle waiter did not wake")
	}
	worker.Core.Steering = []QueuedItem{{Message: "queued"}}
	worker.Core.QueuedInputSuspended = true
	if err := worker.WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
}
