package daemon

import (
	"context"
	"testing"
	"time"
)

func TestPostAdoptionTasksRunIndependently(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	adopted := make(chan struct{})
	reportStarted := make(chan struct{})
	releaseReport := make(chan struct{})
	defer close(releaseReport)
	warmed := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		runPostAdoptionTasks(ctx, adopted, func(context.Context) {
			close(reportStarted)
			<-releaseReport
		}, func(context.Context) { close(warmed) })
	}()
	select {
	case <-warmed:
		t.Fatal("warmup ran before adoption")
	default:
	}
	close(adopted)
	for _, ch := range []<-chan struct{}{reportStarted, warmed, done} {
		select {
		case <-ch:
		case <-ctx.Done():
			t.Fatal("post-adoption tasks did not run independently")
		}
	}
}

func TestPostAdoptionTasksStopOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	adopted := make(chan struct{})
	close(adopted)
	called := false
	runPostAdoptionTasks(ctx, adopted, func(context.Context) { called = true }, func(context.Context) { called = true })
	if called {
		t.Fatal("post-adoption task ran after cancellation")
	}
}
