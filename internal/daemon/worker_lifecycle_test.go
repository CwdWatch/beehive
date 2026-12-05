package daemon

import (
	"context"
	"testing"
	"time"
)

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
