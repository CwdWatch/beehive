package daemon

import (
	"context"
	"sync"
	"testing"
	"time"
)

type navigationAbortProbe struct {
	*ScriptedEngine
	aborted chan struct{}
}

func (e *navigationAbortProbe) AbortInFlightTurn() { e.aborted <- struct{}{} }

func holdNavigationLoop(t *testing.T, ctx context.Context, w *Worker) func() {
	t.Helper()
	loopCtx, stopLoop := context.WithCancel(context.Background())
	loop := newGuardedSessionLoop(loopCtx, w.Core, func(fn func()) { fn(); w.publishLocked() })
	w.sessionMu.Lock()
	w.sessionLoop, w.sessionCancel = loop, stopLoop
	w.sessionMu.Unlock()
	_, releaseLoop := w.acquireSessionLoop()
	started, release, held := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() { held <- loop.Do(ctx, func(*SessionCore) error { close(started); <-release; return nil }) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("loop command did not start")
	}
	var once sync.Once
	unblock := func() {
		once.Do(func() {
			close(release)
			if err := <-held; err != nil {
				t.Error(err)
			}
		})
	}
	t.Cleanup(func() { unblock(); releaseLoop() })
	return unblock
}

func TestNavigationSnapshotRunsOnSessionLoop(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	w.lockCore()
	w.Core.Store = NewSessionFile("/work", nil, 0)
	w.unlockCore()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	unblock := holdNavigationLoop(t, ctx, w)
	done := make(chan error, 1)
	go func() { _, err := w.sessionNavigationFor("switch_session"); done <- err }()
	var err error
	var early bool
	select {
	case err = <-done:
		early = true
	case <-time.After(2 * time.Second):
	}
	unblock()
	if !early {
		select {
		case err = <-done:
		case <-ctx.Done():
			t.Fatal("navigation snapshot did not complete")
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	if early {
		t.Fatal("navigation captured core outside the session loop")
	}
}

func TestNavigationTurnInterruptionRunsOnSessionLoop(t *testing.T) {
	engine := &navigationAbortProbe{ScriptedEngine: &ScriptedEngine{}, aborted: make(chan struct{}, 1)}
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, engine)
	w.lockCore()
	w.Core.Busy = true
	w.unlockCore()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	unblock := holdNavigationLoop(t, ctx, w)
	done := make(chan error, 1)
	go func() { done <- w.waitTurnEnd(ctx) }()
	var early bool
	select {
	case <-engine.aborted:
		early = true
	case <-time.After(2 * time.Second):
	}
	unblock()
	if !early {
		select {
		case <-engine.aborted:
		case <-ctx.Done():
			t.Fatal("turn was not interrupted")
		}
	}
	w.lockCore()
	w.Core.Busy = false
	w.unlockCore()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if early {
		t.Fatal("navigation interrupted the turn outside the session loop")
	}
}

func TestRebindCWDCommitsOnSessionLoop(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	unblock := holdNavigationLoop(t, ctx, w)
	done := make(chan error, 1)
	go func() { done <- w.RebindWorkerCWD("/next") }()
	var early bool
	var err error
	select {
	case err = <-done:
		early = true
	case <-time.After(2 * time.Second):
	}
	unblock()
	if !early {
		select {
		case err = <-done:
		case <-ctx.Done():
			t.Fatal("CWD rebind did not complete")
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	if early {
		t.Fatal("CWD changed outside the session loop")
	}
	if got := w.coreSnapshot().CWD; got != "/next" {
		t.Fatalf("published CWD = %q", got)
	}
}

type navigationReplacementProbe struct {
	*ScriptedEngine
	teardown chan struct{}
}

func (e *navigationReplacementProbe) TeardownForReplacement(context.Context) error {
	close(e.teardown)
	return nil
}
func (e *navigationReplacementProbe) CloseRlmChildren(string) error { return nil }

func TestReplacementInstallsCoreOnSessionLoop(t *testing.T) {
	engine := &navigationReplacementProbe{ScriptedEngine: &ScriptedEngine{}, teardown: make(chan struct{})}
	w := NewWorker(WorkerConfig{ActiveSessionID: "session", AgentDir: t.TempDir()}, engine)
	w.lockCore()
	w.Core.Created = true
	w.Core.Store = NewSessionFile("/old", nil, 0)
	w.unlockCore()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	unblock := holdNavigationLoop(t, ctx, w)
	next := NewSessionFile("/next", nil, 0)
	done := make(chan DaemonResponse, 1)
	go func() { done <- w.runSessionReplacement(ctx, "switch_session", &preparedReplacement{File: next}) }()
	select {
	case <-engine.teardown:
	case <-ctx.Done():
		t.Fatal("replacement teardown did not finish")
	}
	var early bool
	select {
	case <-done:
		early = true
	case <-time.After(2 * time.Second):
	}
	unblock()
	if !early {
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal("replacement did not complete")
		}
	}
	if early {
		t.Fatal("replacement installed core outside the session loop")
	}
	store := w.coreSnapshot().storeSnapshot()
	if store == nil || store.SessionID != next.SessionID() {
		t.Fatal("replacement store was not published")
	}
}
