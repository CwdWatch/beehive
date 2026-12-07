package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

type orphanOrderEngine struct {
	*ScriptedEngine
	runnerDone <-chan struct{}
}

func (e *orphanOrderEngine) DisposeKernel(context.Context) error {
	select {
	case <-e.runnerDone:
		return nil
	default:
		return errors.New("kernel disposed before runner settled")
	}
}

func TestOrphanDisposalJoinsRunnerBeforeKernel(t *testing.T) {
	base, err := NewScriptedEngine(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	cancelled := make(chan struct{})
	w := NewWorker(WorkerConfig{}, &orphanOrderEngine{ScriptedEngine: base, runnerDone: done})
	w.runnerDone = done
	w.cancel = func() { close(cancelled) }
	result := make(chan error, 1)
	go func() { result <- w.DisposeKernel(context.Background()) }()
	select {
	case <-cancelled:
		close(done)
	case err := <-result:
		t.Fatalf("disposal returned before cancelling runner: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("runner was not cancelled")
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("disposal did not finish")
	}
}
