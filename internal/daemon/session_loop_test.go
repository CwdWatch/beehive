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

func TestWorkerCoreSnapshotDoesNotWaitForWriter(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	w.lockCore()
	w.Core.Busy = true
	done := make(chan *SessionSnapshot, 1)
	go func() { done <- w.coreSnapshot() }()
	select {
	case got := <-done:
		if got.Busy {
			t.Fatal("snapshot included unpublished mutation")
		}
	case <-time.After(5 * time.Second):
		w.unlockCore()
		t.Fatal("snapshot blocked on writer")
	}
	w.unlockCore()
	if !w.coreSnapshot().Busy {
		t.Fatal("unlock did not publish mutation")
	}
}

func TestOrphanReadersDoNotWaitForWorkerLock(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	w.lockCore()
	w.Core.Busy = true
	w.Core.ShutdownRequested = true
	w.unlockCore()
	w.lockCore()
	done := make(chan bool, 1)
	go func() { done <- w.ShutdownRequested() && w.HasOngoingSessionWork() }()
	select {
	case got := <-done:
		if !got {
			w.unlockCore()
			t.Fatal("read stale state")
		}
	case <-time.After(5 * time.Second):
		w.unlockCore()
		t.Fatal("reader waited for worker lock")
	}
	w.unlockCore()
}

// setCreatedForTest follows the same publication path as worker creation.
func setCreatedForTest(w *Worker) {
	w.lockCore()
	w.Core.Created = true
	w.unlockCore()
}

func TestRequireCreatedDoesNotWaitForWorkerLock(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	setCreatedForTest(w)
	w.lockCore()
	done := make(chan error, 1)
	go func() { done <- w.requireCreated("get_state") }()
	select {
	case response := <-done:
		if response != nil {
			w.unlockCore()
			t.Fatalf("unexpected response: %+v", response)
		}
	case <-time.After(5 * time.Second):
		w.unlockCore()
		t.Fatal("created reader waited for worker lock")
	}
	w.unlockCore()
}

func TestUnpublishedWorkerSnapshotDoesNotWait(t *testing.T) {
	w := &Worker{Core: NewSessionCore("session")}
	w.lockCore()
	done := make(chan *SessionSnapshot, 1)
	go func() { done <- w.coreSnapshot() }()
	select {
	case state := <-done:
		if state.Created {
			w.unlockCore()
			t.Fatal("unpublished state became visible")
		}
	case <-time.After(5 * time.Second):
		w.unlockCore()
		t.Fatal("unpublished snapshot waited for worker lock")
	}
	w.unlockCore()
}
