package daemon

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestShutdownContextCancelsBlockedRunnerJoin(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "test"}, nil)
	w.recoveryMu.Lock()
	done := make(chan struct{})
	w.runnerDone = done
	entered := make(chan struct{})
	go func() {
		defer close(done)
		close(entered)
		w.checkpointQueueRecovery(QueueCheckpoint{Operation: "turn_end"})
	}()
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	result := make(chan DaemonResponse, 1)
	go func() { result <- w.HandleShutdown(ctx, nil) }()
	select {
	case response := <-result:
		if response.Success || response.Error == nil || !strings.Contains(*response.Error, "deadline exceeded") {
			t.Errorf("shutdown response = %+v, want deadline failure", response)
		}
	case <-time.After(time.Second):
		t.Error("shutdown ignored context while runner checkpoint was blocked")
	}
	w.recoveryMu.Unlock()
	<-done
}
