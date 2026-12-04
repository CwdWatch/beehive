package agent

import (
	"context"
	"testing"
)

func TestAbortSignalWakesAllObservers(t *testing.T) {
	controller := NewAbortController()
	signal := controller.Signal()
	a, b := signal.Aborted(), signal.Aborted()
	controller.Abort()
	for _, ch := range []<-chan struct{}{a, b} {
		select {
		case <-ch:
		case <-context.Background().Done():
			t.Fatal("abort did not wake observer")
		}
	}
	if !signal.IsAborted() {
		t.Fatal("signal must report aborted")
	}
}
func TestRaceWithAbortShortCircuitsPreAborted(t *testing.T) {
	controller := NewAbortController()
	controller.Abort()
	called := false
	_, err := RaceWithAbort(context.Background(), func(context.Context) (int, error) { called = true; return 1, nil }, controller.Signal())
	if !IsAbortError(err) {
		t.Fatalf("want abort error, got %v", err)
	}
	if called {
		t.Fatal("operation called after pre-abort")
	}
}
func TestRaceWithAbortReturnsOperationResult(t *testing.T) {
	v, err := RaceWithAbort(context.Background(), func(context.Context) (int, error) { return 7, nil }, Never())
	if err != nil || v != 7 {
		t.Fatalf("got %d, %v", v, err)
	}
}
func TestRaceWithAbortCancelsOperation(t *testing.T) {
	controller := NewAbortController()
	started := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, err := RaceWithAbort(context.Background(), func(ctx context.Context) (int, error) { close(started); <-ctx.Done(); return 0, ctx.Err() }, controller.Signal())
		result <- err
	}()
	<-started
	controller.Abort()
	if err := <-result; !IsAbortError(err) {
		t.Fatalf("want abort error, got %v", err)
	}
}
