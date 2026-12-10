package daemon

import (
	"context"
	"encoding/json"
	"testing"
)

func TestShutdownTimeoutRejectsPromptAndCanRetry(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "test"}, nil)
	setCreatedForTest(w)
	done := make(chan struct{})
	w.runnerDone = done
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if response := w.HandleShutdown(ctx, nil); response.Success {
		t.Fatal("shutdown succeeded before runner stopped")
	}
	response := w.HandlePrompt(json.RawMessage(`{"message":"late"}`), false)
	if response.Success {
		t.Fatal("prompt admitted after shutdown started")
	}
	if len(w.Snapshot().steeringItems()) != 0 {
		t.Fatal("prompt entered queue after shutdown started")
	}
	close(done)
	if response := w.HandleShutdown(context.Background(), nil); !response.Success {
		t.Fatalf("retry shutdown: %+v", response)
	}
}
