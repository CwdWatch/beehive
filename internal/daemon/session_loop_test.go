package daemon

import (
	"context"
	"testing"
	"time"
)

func TestSessionLoopSnapshotsAndWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	loop := newSessionLoop(ctx, NewSessionCore("session"))
	before := loop.Snapshot()
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- loop.Do(ctx, func(c *SessionCore) error { c.Busy = true; close(started); <-release; c.Created = true; return nil })
	}()
	<-started
	if got := loop.Snapshot(); got.Busy || got.Created {
		t.Fatalf("partial snapshot: %+v", got)
	}
	waiter := make(chan error, 1)
	go func() { waiter <- loop.WaitFor(ctx, func(s *SessionSnapshot) bool { return s.Created }) }()
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-waiter:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiter did not wake")
	}
	if before.Busy || before.Created {
		t.Fatalf("old snapshot changed: %+v", before)
	}
	if got := loop.Snapshot(); !got.Busy || !got.Created {
		t.Fatalf("new snapshot: %+v", got)
	}
}
