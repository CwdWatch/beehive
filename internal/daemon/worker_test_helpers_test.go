package daemon

import (
	"context"
	"sync"
	"testing"
)

// mutateCoreForTest applies and publishes a fixture mutation on the session loop.
func (w *Worker) mutateCoreForTest(t testing.TB, mutate func(*SessionCore)) {
	t.Helper()
	loop, release := w.acquireSessionLoop()
	defer release()
	if err := loop.Do(context.Background(), func(core *SessionCore) error {
		mutate(core)
		return nil
	}); err != nil {
		t.Fatalf("mutate session fixture: %v", err)
	}
}

// holdSessionLoopForTest blocks a command until its returned release is called.
// It also releases the command during test cleanup if the test exits early.
func (w *Worker) holdSessionLoopForTest(t testing.TB) func() {
	t.Helper()
	loop, releaseLoop := w.acquireSessionLoop()
	entered, unblock, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- loop.Do(context.Background(), func(*SessionCore) error {
			close(entered)
			<-unblock
			return nil
		})
	}()
	<-entered
	var once sync.Once
	release := func() {
		once.Do(func() {
			close(unblock)
			if err := <-done; err != nil {
				t.Errorf("release session loop: %v", err)
			}
			releaseLoop()
		})
	}
	t.Cleanup(release)
	return release
}
