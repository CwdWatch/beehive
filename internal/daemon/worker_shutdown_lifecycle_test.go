package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

func TestShutdownPersistsInterruptedTurnForRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery.jsonl")
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: path}, nil)
	w.Core.Created = true
	w.Core.Busy = true
	w.turnCancel = func() {
		w.Mu.Lock()
		w.Core.Busy = false
		close(w.stateChanged)
		w.stateChanged = make(chan struct{})
		w.Mu.Unlock()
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
