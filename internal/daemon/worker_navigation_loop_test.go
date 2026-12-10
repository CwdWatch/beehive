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
