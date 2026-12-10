package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestShutdownPersistsInterruptedTurnForRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery.jsonl")
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: path}, nil)
	w.Core.Created = true
	w.Core.Busy = true
	w.turnCancel = func() {
		w.lockCore()
		w.Core.Busy = false
		close(w.stateChanged)
		w.stateChanged = make(chan struct{})
		w.unlockCore()
	}
	response := w.HandleShutdown(context.Background(), json.RawMessage(`{"daemonShutdown":true}`))
	if !response.Success {
		t.Fatalf("shutdown: %+v", response)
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
	snapshot := snapshots["active"]
	if snapshot.Suspended || len(snapshot.Steering) != 1 || snapshot.Steering[0].Message != restartContinuationPrompt {
		t.Fatalf("restart queue: %+v", snapshot)
	}
}

func TestShutdownWaitsForCompactionToSettle(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.Created = true
	w.Core.Compacting = true
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	response := w.HandleShutdown(ctx, nil)
	if response.Success {
		t.Fatal("shutdown returned while compaction was active")
	}
}

type shutdownOrderEngine struct {
	*ScriptedEngine
	calls []string
}

func (e *shutdownOrderEngine) CloseRlmChildren(reason string) error {
	e.calls = append(e.calls, "children:"+reason)
	return errors.New("unreachable child")
}

func (e *shutdownOrderEngine) DisposeKernel(context.Context) error {
	e.calls = append(e.calls, "kernel")
	return nil
}

func TestShutdownClosesChildrenBeforeDisposingKernel(t *testing.T) {
	base, err := NewScriptedEngine(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	engine := &shutdownOrderEngine{ScriptedEngine: base}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
	w.Core.Created = true
	response := w.HandleShutdown(context.Background(), nil)
	if !response.Success {
		t.Fatalf("shutdown: %+v", response)
	}
	if want := []string{"children:shutdown", "kernel"}; !reflect.DeepEqual(engine.calls, want) {
		t.Fatalf("shutdown order = %v, want %v", engine.calls, want)
	}
}

type blockingShutdownEngine struct {
	*ScriptedEngine
	entered chan struct{}
	release chan struct{}
}

func (e *blockingShutdownEngine) CloseRlmChildren(string) error {
	e.entered <- struct{}{}
	<-e.release
	return nil
}

func TestConcurrentShutdownSharesTeardown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		base, err := NewScriptedEngine(json.RawMessage(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		engine := &blockingShutdownEngine{base, make(chan struct{}, 2), make(chan struct{})}
		w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
		w.Core.Created = true
		replies := make(chan DaemonResponse, 2)
		go func() { replies <- w.HandleShutdown(context.Background(), nil) }()
		<-engine.entered
		go func() { replies <- w.HandleShutdown(context.Background(), nil) }()
		synctest.Wait()
		close(engine.release)
		for range 2 {
			if reply := <-replies; !reply.Success {
				t.Errorf("shutdown failed: %+v", reply)
			}
		}
		if len(engine.entered) != 0 {
			t.Fatal("shutdown entered teardown twice")
		}
	})
}

func TestStopJoinsTurnCheckpoint(t *testing.T) {
	base, err := NewScriptedEngine(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	engine := &lockingTurnEngine{ScriptedEngine: base, called: make(chan struct{})}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", AgentDir: t.TempDir()}, engine)
	engine.lock = &w.recoveryMu
	w.Core.Created = true
	// The turn takes the recovery lock, so its turn-end checkpoint blocks until the test releases it.
	locked := true
	defer func() {
		if locked {
			w.recoveryMu.Unlock()
		}
	}()
	if err := w.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := w.Enqueue(LaneFollowUp, QueuedItem{Message: "test", Priority: PriorityHuman, Policy: TurnDirect}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	select {
	case <-engine.called:
	case <-ctx.Done():
		t.Fatal("turn did not start")
	}
	if err := w.WaitForSettled(ctx); err != nil {
		t.Fatal(err)
	}
	// Mirror the real runner completion into a bubble-owned channel, so Wait can
	// observe Stop blocked even though the runner is waiting on a mutex.
	w.runnerMu.Lock()
	runnerDone := w.runnerDone
	synctest.Test(t, func(t *testing.T) {
		done := make(chan struct{})
		w.runnerDone = done
		w.runnerMu.Unlock()
		stopped := make(chan struct{})
		go func() { w.Stop(); close(stopped) }()
		synctest.Wait()
		select {
		case <-stopped:
			t.Fatal("Stop returned while turn checkpoint was blocked")
		default:
		}
		w.recoveryMu.Unlock()
		locked = false
		<-runnerDone
		close(done)
		select {
		case <-stopped:
		case <-ctx.Done():
			t.Fatal("Stop did not join turn runner")
		}
	})
}

type lockingTurnEngine struct {
	*ScriptedEngine
	lock   *sync.Mutex
	called chan struct{}
}

func (e *lockingTurnEngine) RunPrompt(context.Context, PromptRequest, func(EngineEvent) bool) error {
	e.lock.Lock()
	close(e.called)
	return nil
}
