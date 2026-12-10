package daemon

import (
	"context"
	"reflect"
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

func TestPeerGrantContextDoesNotWaitForWorkerLock(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session", WorkerInstanceID: "worker"}, nil)
	setCreatedForTest(w)
	w.Mu.Lock()
	done := make(chan GrantContext, 1)
	go func() { done <- w.grantContext() }()
	select {
	case got := <-done:
		w.Mu.Unlock()
		if got != (GrantContext{WorkerInstanceID: "worker", ActiveSessionID: "session", SessionCreated: true}) {
			t.Fatalf("grant context: %+v", got)
		}
	case <-time.After(time.Second):
		w.Mu.Unlock()
		t.Fatal("grant context waited for worker lock")
	}
}

func TestFactorySpecCountDoesNotWaitForWorkerLock(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	setCreatedForTest(w)
	w.Mu.Lock()
	done := make(chan DaemonResponse, 1)
	go func() { done <- w.HandleFactoryActivity(context.Background(), []byte(`{"action":"graph"}`)) }()
	select {
	case got := <-done:
		w.Mu.Unlock()
		if !got.Success {
			t.Fatalf("factory response: %+v", got)
		}
	case <-time.After(time.Second):
		w.Mu.Unlock()
		t.Fatal("factory spec count waited for worker lock")
	}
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

func TestWorkerSnapshotPublishesMatchingStoreSlot(t *testing.T) {
	a, b := NewSessionFile("/a", nil, 0), NewSessionFile("/b", nil, 0)
	a.Path = "/a/session"
	a.publishStoreState()
	b.Path = "/b/session"
	b.publishStoreState()
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	w.lockCore()
	w.Core.CWD, w.Core.Store = "/a", a
	w.unlockCore()
	old := w.coreSnapshot()
	if got := old.storeSnapshot(); got == nil || old.CWD != "/a" || got.Path != "/a/session" {
		t.Fatalf("old snapshot: %+v / %+v", old, got)
	}
	w.lockCore()
	w.Core.CWD, w.Core.Store = "/b", b
	if got := w.coreSnapshot(); got.CWD != "/a" || got.storeSnapshot().Path != "/a/session" {
		w.unlockCore()
		t.Fatalf("unpublished replacement: %+v", got)
	}
	w.unlockCore()
	got := w.coreSnapshot()
	if got.CWD != "/b" || got.storeSnapshot() == nil || got.storeSnapshot().Path != "/b/session" {
		t.Fatalf("replacement snapshot: %+v / %+v", got, got.storeSnapshot())
	}
	if old.CWD != "/a" || old.storeSnapshot().Path != "/a/session" {
		t.Fatal("held snapshot changed store slot")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 1000; i++ {
			w.lockCore()
			if i%2 == 0 {
				w.Core.CWD, w.Core.Store = "/a", a
			} else {
				w.Core.CWD, w.Core.Store = "/b", b
			}
			w.unlockCore()
		}
	}()
	for {
		current := w.coreSnapshot()
		store := current.storeSnapshot()
		if store == nil || store.Path != current.CWD+"/session" {
			t.Fatalf("mismatched snapshot: %+v / %+v", current, store)
		}
		select {
		case <-done:
			return
		default:
		}
	}
}

func TestPublishedQueueViewTracksMutationsWithoutAliasing(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	label := "first"
	w.lockCore()
	w.Core.Enqueue(LaneSteering, QueuedItem{Message: "body", Preview: &label})
	w.Core.Enqueue(LaneFollowUp, QueuedItem{Message: "injected", Policy: TurnInjected})
	w.Core.ActiveAction = rawJSON(SessionActionActive{Kind: "tool", Phase: "running", Label: &label})
	want := sessionSnapshot(w.Core)
	w.unlockCore()
	first := w.coreSnapshot()
	if got := first.sessionActions(); !reflect.DeepEqual(got, want) {
		t.Fatalf("initial actions = %+v, want %+v", got, want)
	}
	w.lockCore()
	w.Core.Busy = true
	w.Core.ActiveAction = nil
	w.unlockCore()
	second := w.coreSnapshot()
	if first.queueView != second.queueView {
		t.Fatal("unchanged queue was rebuilt")
	}
	if second.sessionActions().Active != nil || first.sessionActions().Active == nil {
		t.Fatal("active action was not captured independently")
	}
	w.lockCore()
	w.Core.mutateQueue(LaneSteering, func(items []QueuedItem) { items[0].Message = "updated"; items[0].Preview = nil })
	w.unlockCore()
	third := w.coreSnapshot()
	if third.queueView == second.queueView {
		t.Fatal("queue mutation did not rebuild view")
	}
	if got := third.sessionActions().Steering; !reflect.DeepEqual(got, []string{"updated"}) {
		t.Fatalf("updated steering: %v", got)
	}
	exposed := first.sessionActions()
	exposed.Steering[0] = "caller mutation"
	if got := first.sessionActions().Steering; !reflect.DeepEqual(got, []string{"first"}) {
		t.Fatalf("held snapshot changed: %v", got)
	}
}

func TestWorkerSessionLoopLivesUntilLastRelease(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	first, releaseFirst := w.acquireSessionLoop()
	second, releaseSecond := w.acquireSessionLoop()
	if first != second {
		releaseFirst()
		releaseSecond()
		t.Fatal("worker created multiple active session loops")
	}
	releaseFirst()
	select {
	case <-first.stopped:
		releaseSecond()
		t.Fatal("session loop stopped while still in use")
	default:
	}
	releaseSecond()
	select {
	case <-first.stopped:
	default:
		t.Fatal("session loop did not stop after its last release")
	}
}
