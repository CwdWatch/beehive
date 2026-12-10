package daemon

import (
	"context"
	"reflect"
	"testing"
	"time"
)

func newSessionLoop(ctx context.Context, core *SessionCore) *sessionLoop {
	return newSessionLoopWithPublisher(ctx, core, nil)
}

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
	loop, releaseLoop := w.acquireSessionLoop()
	defer releaseLoop()
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- loop.Do(context.Background(), func(c *SessionCore) error { c.Busy = true; close(started); <-release; return nil })
	}()
	<-started
	snapshots := make(chan *SessionSnapshot, 1)
	go func() { snapshots <- w.coreSnapshot() }()
	select {
	case got := <-snapshots:
		if got.Busy {
			close(release)
			t.Fatal("snapshot included unpublished mutation")
		}
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("snapshot blocked on session loop")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !w.coreSnapshot().Busy {
		t.Fatal("command did not publish mutation")
	}
}

func TestOrphanReadersDoNotWaitForWorkerLock(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	w.mutateCoreForTest(t, func(c *SessionCore) { c.Busy = true; c.ShutdownRequested = true })
	release := w.holdSessionLoopForTest(t)
	defer release()
	done := make(chan bool, 1)
	go func() { done <- w.ShutdownRequested() && w.HasOngoingSessionWork() }()
	select {
	case got := <-done:
		if !got {
			t.Fatal("read stale state")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reader waited for session loop")
	}
}

// setCreatedForTest follows the same publication path as worker creation.
func setCreatedForTest(w *Worker) {
	loop, release := w.acquireSessionLoop()
	defer release()
	if err := loop.Do(context.Background(), func(c *SessionCore) error { c.Created = true; return nil }); err != nil {
		panic(err)
	}
}

func TestRequireCreatedDoesNotWaitForWorkerLock(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	setCreatedForTest(w)
	release := w.holdSessionLoopForTest(t)
	defer release()
	done := make(chan error, 1)
	go func() { done <- w.requireCreated("get_state") }()
	select {
	case response := <-done:
		if response != nil {
			t.Fatalf("unexpected response: %+v", response)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("created reader waited for session loop")
	}
}

func TestPeerGrantContextDoesNotWaitForWorkerLock(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session", WorkerInstanceID: "worker"}, nil)
	setCreatedForTest(w)
	release := w.holdSessionLoopForTest(t)
	defer release()
	done := make(chan GrantContext, 1)
	go func() { done <- w.grantContext() }()
	select {
	case got := <-done:
		if got != (GrantContext{WorkerInstanceID: "worker", ActiveSessionID: "session", SessionCreated: true}) {
			t.Fatalf("grant context: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("grant context waited for session loop")
	}
}

func TestFactorySpecCountDoesNotWaitForWorkerLock(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	setCreatedForTest(w)
	release := w.holdSessionLoopForTest(t)
	defer release()
	done := make(chan DaemonResponse, 1)
	go func() { done <- w.HandleFactoryActivity(context.Background(), []byte(`{"action":"graph"}`)) }()
	select {
	case got := <-done:
		if !got.Success {
			t.Fatalf("factory response: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("factory spec count waited for session loop")
	}
}

func TestWorkerSnapshotPublishesMatchingStoreSlot(t *testing.T) {
	a, b := NewSessionFile("/a", nil, 0), NewSessionFile("/b", nil, 0)
	a.Path = "/a/session"
	a.publishStoreState()
	b.Path = "/b/session"
	b.publishStoreState()
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	w.mutateCoreForTest(t, func(c *SessionCore) { c.CWD, c.Store = "/a", a })
	old := w.coreSnapshot()
	if got := old.storeSnapshot(); got == nil || old.CWD != "/a" || got.Path != "/a/session" {
		t.Fatalf("old snapshot: %+v / %+v", old, got)
	}
	loop, releaseLoop := w.acquireSessionLoop()
	started, release, commandDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		commandDone <- loop.Do(context.Background(), func(c *SessionCore) error {
			c.CWD, c.Store = "/b", b
			close(started)
			<-release
			return nil
		})
	}()
	<-started
	if got := w.coreSnapshot(); got.CWD != "/a" || got.storeSnapshot().Path != "/a/session" {
		close(release)
		<-commandDone
		releaseLoop()
		t.Fatalf("unpublished replacement: %+v", got)
	}
	close(release)
	if err := <-commandDone; err != nil {
		releaseLoop()
		t.Fatal(err)
	}
	releaseLoop()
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
			w.mutateCoreForTest(t, func(c *SessionCore) {
				if i%2 == 0 {
					c.CWD, c.Store = "/a", a
				} else {
					c.CWD, c.Store = "/b", b
				}
			})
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
	var want = sessionSnapshot(w.Core)
	w.mutateCoreForTest(t, func(c *SessionCore) {
		c.Enqueue(LaneSteering, QueuedItem{Message: "body", Preview: &label})
		c.Enqueue(LaneFollowUp, QueuedItem{Message: "injected", Policy: TurnInjected})
		c.ActiveAction = rawJSON(SessionActionActive{Kind: "tool", Phase: "running", Label: &label})
		want = sessionSnapshot(c)
	})
	first := w.coreSnapshot()
	if got := first.sessionActions(); !reflect.DeepEqual(got, want) {
		t.Fatalf("initial actions = %+v, want %+v", got, want)
	}
	w.mutateCoreForTest(t, func(c *SessionCore) { c.Busy = true; c.ActiveAction = nil })
	second := w.coreSnapshot()
	if first.queueView != second.queueView {
		t.Fatal("unchanged queue was rebuilt")
	}
	if second.sessionActions().Active != nil || first.sessionActions().Active == nil {
		t.Fatal("active action was not captured independently")
	}
	w.mutateCoreForTest(t, func(c *SessionCore) {
		c.mutateQueue(LaneSteering, func(items []QueuedItem) { items[0].Message = "updated"; items[0].Preview = nil })
	})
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
