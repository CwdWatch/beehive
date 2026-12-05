package daemon

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
)

func TestHandleCompactionMapsSkippedOutcome(t *testing.T) {
	engine, err := NewScriptedEngine(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
	worker.Core.Created = true
	response := worker.HandleCompaction(context.Background(), json.RawMessage(`{"customInstructions":7,"whenBusy":false}`))
	if response.Success || response.Error == nil {
		t.Fatalf("unexpected compaction response: %#v", response)
	}
	if worker.Core.Compacting != false || worker.Core.QueuedInputSuspended != true {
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
