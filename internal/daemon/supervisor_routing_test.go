package daemon

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAwaitRouteReadyReturnsDistinctDeadlineTimeout(t *testing.T) {
	supervisor := &Supervisor{}
	resident := NewResidentWorker("worker-1", WorkerDescriptor{}, "")
	err := supervisor.awaitRouteReady(context.Background(), resident, time.Now().Add(20*time.Millisecond))
	if !IsWorkerRouteError(err, WorkerRouteTimedOut) {
		t.Fatalf("awaitRouteReady() = %v, want WorkerRouteTimedOut", err)
	}
}

func TestAwaitRouteReadyPropagatesCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	supervisor := &Supervisor{}
	resident := NewResidentWorker("worker-1", WorkerDescriptor{}, "")
	err := supervisor.awaitRouteReady(ctx, resident, time.Now().Add(time.Second))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("awaitRouteReady() = %v, want context.Canceled", err)
	}
}
