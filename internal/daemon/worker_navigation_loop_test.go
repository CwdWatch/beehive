package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

type navigationAbortProbe struct {
	*ScriptedEngine
	aborted chan struct{}
}

func (e *navigationAbortProbe) AbortInFlightTurn() { e.aborted <- struct{}{} }

func installNavigationLoop(t *testing.T, w *Worker) *sessionLoop {
	t.Helper()
	loop, releaseLoop := w.acquireSessionLoop()
	t.Cleanup(releaseLoop)
	return loop
}

func holdSessionLoop(t *testing.T, ctx context.Context, loop *sessionLoop) func() {
	t.Helper()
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
	t.Cleanup(unblock)
	return unblock
}

func holdNavigationLoop(t *testing.T, ctx context.Context, w *Worker) func() {
	t.Helper()
	return holdSessionLoop(t, ctx, installNavigationLoop(t, w))
}

func TestNavigationSnapshotRunsOnSessionLoop(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	w.mutateCoreForTest(t, func(core *SessionCore) {
		core.Store = NewSessionFile("/work", nil, 0)
	})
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
	w.mutateCoreForTest(t, func(core *SessionCore) {
		core.Busy = true
	})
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
	w.mutateCoreForTest(t, func(core *SessionCore) {
		core.Busy = false
	})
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
	teardown        chan struct{}
	teardownRelease chan struct{}
	teardownErr     error
	abort           func()
}

func (e *navigationReplacementProbe) AbortInFlightTurn() {
	if e.abort != nil {
		e.abort()
	}
}

func (e *navigationReplacementProbe) TeardownForReplacement(ctx context.Context) error {
	close(e.teardown)
	if e.teardownRelease != nil {
		select {
		case <-e.teardownRelease:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return e.teardownErr
}
func (e *navigationReplacementProbe) CloseRlmChildren(string) error                 { return nil }
func (e *navigationReplacementProbe) ClearSessionClosed()                           {}
func (e *navigationReplacementProbe) ConfigureRLMIdentity(RlmSessionIdentity) error { return nil }
func (e *navigationReplacementProbe) ReseedRlmChildren(context.Context) error       { return nil }

func TestReplacementInstallsCoreOnSessionLoop(t *testing.T) {
	engine := &navigationReplacementProbe{ScriptedEngine: &ScriptedEngine{}, teardown: make(chan struct{}), teardownRelease: make(chan struct{})}
	w := NewWorker(WorkerConfig{ActiveSessionID: "session", AgentDir: t.TempDir()}, engine)
	w.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created = true
		core.Store = NewSessionFile("/old", nil, 0)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	loop := installNavigationLoop(t, w)
	next := NewSessionFile("/next", nil, 0)
	done := make(chan DaemonResponse, 1)
	go func() { done <- w.runSessionReplacement(ctx, "switch_session", &preparedReplacement{File: next}) }()
	select {
	case <-engine.teardown:
	case <-ctx.Done():
		t.Fatal("replacement teardown did not finish")
	}
	unblock := holdSessionLoop(t, ctx, loop)
	close(engine.teardownRelease)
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

func TestReplacementTeardownMarksCoreOnSessionLoop(t *testing.T) {
	engine := &navigationReplacementProbe{ScriptedEngine: &ScriptedEngine{}, teardown: make(chan struct{})}
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, engine)
	canceled := make(chan struct{}, 1)
	w.mutateCoreForTest(t, func(core *SessionCore) {
		core.Busy = true
		core.Enqueue(LaneSteering, QueuedItem{Message: "queued"})
	})
	aborted := make(chan struct{})
	engine.abort = func() {
		close(aborted)
		canceled <- struct{}{}
	}
	go func() {
		<-aborted
		w.mutateCoreForTest(t, func(core *SessionCore) { core.Busy = false })
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	unblock := holdNavigationLoop(t, ctx, w)
	done := make(chan error, 1)
	go func() { done <- w.TeardownForReplacement(ctx) }()
	var early bool
	select {
	case <-canceled:
		early = true
	case <-time.After(2 * time.Second):
	}
	if early {
		<-done
	}
	unblock()
	if !early {
		select {
		case <-canceled:
		case <-ctx.Done():
			t.Fatal("replacement did not mark the core")
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if early {
		t.Fatal("replacement teardown marked the core outside the session loop")
	}
}

func TestReplacementWithdrawalFailureKeepsQueue(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "session.jsonl")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	mailbox, _, _, err := openTestInputMailbox(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{ActiveSessionID: "session", AgentDir: dir}, nil)
	w.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created, core.Store = true, store
	})
	w.recoveryMu.Lock()
	w.mailbox = mailbox
	w.recoveryMu.Unlock()
	if response := w.HandleQueue(json.RawMessage(`{"message":"pending"}`), LaneSteering); !response.Success {
		t.Fatal(response.Error)
	}
	before := w.coreSnapshot().sessionActions()
	w.recoveryMu.Lock()
	err = mailbox.Close()
	w.recoveryMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := w.TeardownForReplacement(context.Background()); err == nil {
		t.Fatal("replacement accepted a failed mailbox withdrawal")
	}
	if after := w.coreSnapshot().sessionActions(); !reflect.DeepEqual(after, before) {
		t.Fatalf("queue changed after failed withdrawal: before=%+v after=%+v", before, after)
	}
}

func TestReplacementPauseReleaseWakesQueuedWork(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	outer := w.inputPauses.HoldQueuedWorkPause("outer")
	inner := w.inputPauses.HoldQueuedWorkPause("inner")
	w.releaseQueuedWorkPause(inner)
	select {
	case <-w.Work:
	case <-time.After(5 * time.Second):
		t.Fatal("inner pause release did not wake the runner")
	}
	if !w.inputPauses.Paused() {
		t.Fatal("outer pause was released too early")
	}
	w.releaseQueuedWorkPause(outer)
	select {
	case <-w.Work:
	case <-time.After(5 * time.Second):
		t.Fatal("final pause release did not wake the runner")
	}
	if w.inputPauses.Paused() {
		t.Fatal("final pause remains held")
	}
}

func TestOldGoalAdmissionRejectedDuringReplacement(t *testing.T) {
	for _, persistent := range []bool{false, true} {
		name := "no-session"
		if persistent {
			name = "file-backed"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
			engine := &navigationReplacementProbe{ScriptedEngine: &ScriptedEngine{}, teardown: make(chan struct{}), teardownRelease: make(chan struct{})}
			w := NewWorker(WorkerConfig{ActiveSessionID: "session", AgentDir: dir}, engine)
			old, next := NewSessionFile(dir, nil, 0), NewSessionFile(dir, nil, 0)
			var oldMailbox *core.Mailbox
			if persistent {
				old.Path, next.Path = filepath.Join(dir, "old.jsonl"), filepath.Join(dir, "next.jsonl")
				if err := old.Rewrite(); err != nil {
					t.Fatal(err)
				}
				if err := next.Rewrite(); err != nil {
					t.Fatal(err)
				}
				var err error
				oldMailbox, _, _, err = openTestInputMailbox(old, nil)
				if err != nil {
					t.Fatal(err)
				}
				w.recoveryMu.Lock()
				w.mailbox = oldMailbox
				w.recoveryMu.Unlock()
			}
			w.mutateCoreForTest(t, func(core *SessionCore) {
				core.Created, core.Store = true, old
			})
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			replaced := make(chan DaemonResponse, 1)
			go func() { replaced <- w.runSessionReplacement(ctx, "switch_session", &preparedReplacement{File: next}) }()
			select {
			case <-engine.teardown:
			case <-ctx.Done():
				t.Fatal("replacement did not reach teardown barrier")
			}
			admitted := make(chan error, 1)
			go func() { admitted <- w.AdmitGoalFollowUp(GoalTurnEndWork{Text: "goal continuation"}) }()
			var admitErr error
			select {
			case admitErr = <-admitted:
			case <-ctx.Done():
				close(engine.teardownRelease)
				<-replaced
				t.Fatal("old goal admission blocked during replacement")
			}
			close(engine.teardownRelease)
			response := <-replaced
			if !errors.Is(admitErr, errEngineSessionReplaced) {
				t.Fatalf("goal admission = %v", admitErr)
			}
			if !response.Success {
				t.Fatalf("replacement failed: %#v", response)
			}
			if oldMailbox != nil && len(oldMailbox.Pending()) != 0 {
				t.Fatal("goal was admitted into the old mailbox")
			}
			actions := w.coreSnapshot().sessionActions()
			if len(actions.FollowUps) != 0 {
				t.Fatalf("old goal reached new queue: %+v", actions)
			}
			if persistent {
				w.recoveryMu.Lock()
				pending := w.mailbox.Pending()
				w.recoveryMu.Unlock()
				if len(pending) != 0 {
					t.Fatalf("new mailbox pending = %+v", pending)
				}
			}

		})
	}
}

func TestReplacementDoesNotDeadlockTurnEndAdmission(t *testing.T) {
	dir := t.TempDir()
	engine := &navigationReplacementProbe{ScriptedEngine: &ScriptedEngine{}, teardown: make(chan struct{})}
	w := NewWorker(WorkerConfig{ActiveSessionID: "session", AgentDir: dir}, engine)
	w.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created, core.Busy, core.Store = true, true, NewSessionFile(dir, nil, 0)
	})
	abort := make(chan struct{})
	engine.abort = func() { close(abort) }
	admitted := make(chan error, 1)
	go func() {
		<-abort
		err := w.AdmitGoalFollowUp(GoalTurnEndWork{Text: "turn-end continuation"})
		w.mutateCoreForTest(t, func(core *SessionCore) {
			core.Busy = false
		})
		admitted <- err
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	response := w.runSessionReplacement(ctx, "switch_session", &preparedReplacement{File: NewSessionFile(dir, nil, 0)})
	select {
	case err := <-admitted:
		if !errors.Is(err, errEngineSessionReplaced) {
			t.Fatalf("turn-end admission = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("turn-end admission did not complete")
	}
	if !response.Success {
		t.Fatalf("replacement could not settle the turn: %#v", response)
	}
}

func TestFailedReplacementKeepsOldEngineGeneration(t *testing.T) {
	dir := t.TempDir()
	engine := &navigationReplacementProbe{ScriptedEngine: &ScriptedEngine{}, teardown: make(chan struct{}), teardownErr: errors.New("teardown failed")}
	w := NewWorker(WorkerConfig{ActiveSessionID: "session", AgentDir: dir}, engine)
	w.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created, core.Store = true, NewSessionFile(dir, nil, 0)
	})
	generation := w.replacementGeneration.Load()
	response := w.runSessionReplacement(context.Background(), "switch_session", &preparedReplacement{File: NewSessionFile(dir, nil, 0)})
	if response.Success {
		t.Fatal("replacement unexpectedly succeeded")
	}
	if err := w.admitGoalFollowUp(generation, GoalTurnEndWork{Text: "old continuation"}); err != nil {
		t.Fatal(err)
	}
	if got := w.coreSnapshot().sessionActions().FollowUps; !reflect.DeepEqual(got, []string{"old continuation"}) {
		t.Fatalf("old queue = %v", got)
	}
}

func TestOldEngineAdmissionsRejectedAfterReplacement(t *testing.T) {
	dir := t.TempDir()
	engine := &navigationReplacementProbe{ScriptedEngine: &ScriptedEngine{}, teardown: make(chan struct{})}
	w := NewWorker(WorkerConfig{ActiveSessionID: "session", AgentDir: dir}, engine)
	w.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created, core.Store = true, NewSessionFile(dir, nil, 0)
	})
	old := w.workerEngineWiring(nil)
	response := w.runSessionReplacement(context.Background(), "switch_session", &preparedReplacement{File: NewSessionFile(dir, nil, 0)})
	if !response.Success {
		t.Fatalf("replacement failed: %#v", response)
	}
	if err := old.GoalAdmission(GoalTurnEndWork{Text: "stale goal"}); !errors.Is(err, errEngineSessionReplaced) {
		t.Fatalf("old goal = %v", err)
	}
	if err := old.AutonomousAdmission("stale autonomous", 0); !errors.Is(err, errEngineSessionReplaced) {
		t.Fatalf("old autonomous = %v", err)
	}
	current := w.workerEngineWiring(nil)
	if err := current.GoalAdmission(GoalTurnEndWork{Text: "new goal"}); err != nil {
		t.Fatal(err)
	}
	if got := w.coreSnapshot().sessionActions().FollowUps; !reflect.DeepEqual(got, []string{"new goal"}) {
		t.Fatalf("new queue = %v", got)
	}
}

func TestExternalDeliveryWaitsForSessionReplacement(t *testing.T) {
	dir := t.TempDir()
	engine := &navigationReplacementProbe{ScriptedEngine: &ScriptedEngine{}, teardown: make(chan struct{}), teardownRelease: make(chan struct{})}
	w := NewWorker(WorkerConfig{ActiveSessionID: "session", AgentDir: dir}, engine)
	old, next := NewSessionFile(dir, nil, 0), NewSessionFile(dir, nil, 0)
	w.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created, core.Store = true, old
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	replaced := make(chan DaemonResponse, 1)
	go func() { replaced <- w.runSessionReplacement(ctx, "switch_session", &preparedReplacement{File: next}) }()
	select {
	case <-engine.teardown:
	case <-ctx.Done():
		t.Fatal("replacement did not reach teardown barrier")
	}
	delivered := make(chan DaemonResponse, 1)
	go func() {
		delivered <- w.HandleWorkerDeliverMessage(json.RawMessage(`{"message":"external","sender":{"activeSessionId":"other"}}`))
	}()
	var early bool
	var delivery DaemonResponse
	select {
	case delivery = <-delivered:
		early = true
	case <-time.After(2 * time.Second):
	}
	close(engine.teardownRelease)
	response := <-replaced
	if !early {
		select {
		case delivery = <-delivered:
		case <-ctx.Done():
			t.Fatal("external delivery did not resume")
		}
	}
	if early {
		t.Fatal("external delivery completed before replacement")
	}
	if !response.Success || !delivery.Success {
		t.Fatalf("replacement=%+v delivery=%+v", response, delivery)
	}
	if len(w.coreSnapshot().sessionActions().Steering) != 1 {
		t.Fatalf("new queue = %+v", w.coreSnapshot().sessionActions())
	}
}

func TestOldGoalRejectsWithoutWaitingForRecoveryLock(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	callback := w.workerEngineWiring(nil).GoalAdmission
	state := &sessionReplacementState{generation: 1, done: make(chan struct{})}
	w.replacement.Store(state)
	w.recoveryMu.Lock()
	var pending atomic.Bool
	pending.Store(true)
	done := make(chan error, 1)
	go func() { done <- callback(GoalTurnEndWork{Text: "old", PendingHandle: &pending}) }()
	var early bool
	var err error
	select {
	case err = <-done:
		early = true
	case <-time.After(2 * time.Second):
	}
	w.recoveryMu.Unlock()
	if !early {
		err = <-done
	}
	w.replacement.Store(nil)
	close(state.done)
	if !early {
		t.Fatal("old engine admission waited for the recovery lock")
	}
	if !errors.Is(err, errEngineSessionReplaced) {
		t.Fatalf("old goal = %v", err)
	}
	if pending.Load() {
		t.Fatal("rejected old goal retained its pending handle")
	}
}
