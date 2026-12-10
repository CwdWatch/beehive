package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestSetSessionContextWaitsForSessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	worker.Core.Store = NewSessionFile(t.TempDir(), nil, 0)
	setCreatedForTest(worker)
	ctx, cancel := context.WithCancel(context.Background())
	loop := newSessionLoop(ctx, worker.Core)
	worker.sessionMu.Lock()
	worker.sessionLoop, worker.sessionRefs = loop, 1
	worker.sessionMu.Unlock()
	entered, unblock := make(chan struct{}), make(chan struct{})
	barrier := make(chan error, 1)
	go func() {
		barrier <- loop.Do(context.Background(), func(*SessionCore) error { close(entered); <-unblock; return nil })
	}()
	<-entered
	done := make(chan DaemonResponse, 1)
	go func() { done <- worker.HandleSetSessionContext(json.RawMessage(`{"messages":[]}`)) }()
	var early bool
	var response DaemonResponse
	select {
	case response = <-done:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	if !early {
		response = <-done
	}
	cancel()
	<-loop.stopped
	if early {
		t.Fatal("context edit bypassed the session loop")
	}
	if !response.Success {
		t.Fatalf("context edit: %v", responseError(response))
	}
}

type blockedContextRebuilder struct {
	SessionEngine
	started chan struct{}
	release chan struct{}
	worker  *Worker
	applied chan string
}

func (e *blockedContextRebuilder) rebuildSessionContextIfCurrent(_ []types.FileEntry, _ core.GoalBranchReload, current func() bool) error {
	close(e.started)
	<-e.release
	if !current() {
		if e.applied != nil {
			e.applied <- "discarded"
		}
		return errEngineSessionReplaced
	}
	if e.applied != nil {
		e.applied <- e.worker.coreSnapshot().Generation
	}
	return nil
}

func TestContextRebuildLeavesSessionLoopResponsive(t *testing.T) {
	engine := &blockedContextRebuilder{started: make(chan struct{}), release: make(chan struct{})}
	worker := NewWorker(WorkerConfig{}, engine)
	worker.Core.Store = NewSessionFile(t.TempDir(), nil, 0)
	setCreatedForTest(worker)
	done := make(chan DaemonResponse, 1)
	go func() {
		done <- worker.HandleSetSessionContext(json.RawMessage(`{"messages":[{"role":"user","content":"new"}]}`))
	}()
	select {
	case <-engine.started:
	case <-time.After(2 * time.Second):
		close(engine.release)
		t.Fatal("context rebuild did not start")
	}
	loop, release := worker.acquireSessionLoop()
	checked := make(chan error, 1)
	go func() { checked <- loop.Do(context.Background(), func(*SessionCore) error { return nil }) }()
	var early bool
	var err error
	select {
	case err = <-checked:
		early = true
	case <-time.After(2 * time.Second):
	}
	close(engine.release)
	response := <-done
	if !early {
		err = <-checked
	}
	release()
	if !early {
		t.Fatal("context rebuild blocked the session loop")
	}
	if err != nil || !response.Success {
		t.Fatalf("rebuild: loop=%v, response=%v", err, responseError(response))
	}
}

func TestContextRebuildCannotApplyToReplacement(t *testing.T) {
	engine := &blockedContextRebuilder{started: make(chan struct{}), release: make(chan struct{}), applied: make(chan string, 1)}
	worker := NewWorker(WorkerConfig{}, engine)
	engine.worker = worker
	worker.mutateCoreForTest(t, func(session *SessionCore) {
		session.Store = NewSessionFile(t.TempDir(), nil, 0)
		session.Generation = "old"
		session.Created = true
	})
	done := make(chan DaemonResponse, 1)
	go func() {
		done <- worker.HandleSetSessionContext(json.RawMessage(`{"messages":[{"role":"user","content":"old context"}]}`))
	}()
	select {
	case <-engine.started:
	case <-time.After(2 * time.Second):
		close(engine.release)
		t.Fatal("context rebuild did not start")
	}
	nextStore := NewSessionFile(t.TempDir(), nil, 0)
	replacement := make(chan error, 1)
	go func() {
		worker.replacementGate.Lock()
		loop, release := worker.acquireSessionLoop()
		err := loop.Do(context.Background(), func(session *SessionCore) error {
			session.Generation = "new"
			session.Store = nextStore
			return nil
		})
		release()
		worker.replacementGate.Unlock()
		replacement <- err
	}()
	var early bool
	var replacementErr error
	select {
	case replacementErr = <-replacement:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(engine.release)
	applied := <-engine.applied
	response := <-done
	if !early {
		replacementErr = <-replacement
	}
	if replacementErr != nil {
		t.Fatal(replacementErr)
	}
	if !early || applied != "discarded" {
		t.Fatalf("replacement did not discard old rebuild: early=%v result=%q", early, applied)
	}
	if response.Success {
		t.Fatal("stale context edit reported success")
	}
}

func TestStaleContextRebuildReleasesOldCompactionBarrier(t *testing.T) {
	engine := &blockedContextRebuilder{started: make(chan struct{}), release: make(chan struct{})}
	worker := NewWorker(WorkerConfig{}, engine)
	worker.mutateCoreForTest(t, func(session *SessionCore) {
		session.Store = NewSessionFile(t.TempDir(), nil, 0)
		session.Generation = "old"
		session.Created = true
	})
	done := make(chan DaemonResponse, 1)
	go func() {
		done <- worker.HandleSetSessionContext(json.RawMessage(`{"messages":[{"role":"user","content":"old"}]}`))
	}()
	select {
	case <-engine.started:
	case <-time.After(2 * time.Second):
		close(engine.release)
		t.Fatal("context rebuild did not start")
	}
	state := &sessionReplacementState{generation: worker.replacementGeneration.Add(1), done: make(chan struct{})}
	worker.replacement.Store(state)
	close(engine.release)
	response := <-done
	if response.Success {
		t.Fatal("stale context edit reported success")
	}
	if worker.coreSnapshot().Compacting {
		t.Fatal("stale rebuild left old session compacting")
	}
	worker.replacement.Store(nil)
	close(state.done)
}

func TestContextEditRejectsReplacementBeforePreparation(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	store := NewSessionFile(t.TempDir(), nil, 0)
	worker.mutateCoreForTest(t, func(session *SessionCore) {
		session.Store = store
		session.Created = true
	})
	ctx, cancel := context.WithCancel(context.Background())
	loop := newSessionLoop(ctx, worker.Core)
	worker.sessionMu.Lock()
	worker.sessionLoop, worker.sessionRefs = loop, 1
	worker.sessionMu.Unlock()
	entered, unblock := make(chan struct{}), make(chan struct{})
	barrier := make(chan error, 1)
	go func() {
		barrier <- loop.Do(context.Background(), func(*SessionCore) error { close(entered); <-unblock; return nil })
	}()
	<-entered
	done := make(chan DaemonResponse, 1)
	go func() {
		done <- worker.HandleSetSessionContext(json.RawMessage(`{"messages":[{"role":"user","content":"stale"}]}`))
	}()
	select {
	case <-done:
		close(unblock)
		t.Fatal("edit bypassed blocked loop")
	case <-time.After(200 * time.Millisecond):
	}
	state := &sessionReplacementState{generation: worker.replacementGeneration.Add(1), done: make(chan struct{})}
	worker.replacement.Store(state)
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	response := <-done
	worker.replacement.Store(nil)
	close(state.done)
	cancel()
	<-loop.stopped
	if response.Success || len(store.Entries) != 0 {
		t.Fatalf("stale edit changed transcript: success=%v entries=%d", response.Success, len(store.Entries))
	}
}

func TestGuardedRebuildChecksGenerationAfterAcquiringBuildLock(t *testing.T) {
	engine := &AgentSessionEngine{}
	var current atomic.Bool
	current.Store(true)
	started := make(chan struct{})
	done := make(chan error, 1)
	engine.buildMu.Lock()
	go func() {
		close(started)
		done <- engine.rebuildSessionContextIfCurrent(nil, core.GoalBranchReloadSameTimeline, current.Load)
	}()
	<-started
	current.Store(false)
	engine.buildMu.Unlock()
	if err := <-done; !errors.Is(err, errEngineSessionReplaced) {
		t.Fatalf("rebuild error = %v", err)
	}
	engine.buildMu.Lock()
	pending := engine.pendingBranch
	engine.buildMu.Unlock()
	if pending != nil {
		t.Fatal("stale rebuild installed pending context")
	}
}

func TestAgentSessionRebuildAdoptsBranchesBeforeAndAfterBuild(t *testing.T) {
	dir := t.TempDir()
	engine := &AgentSessionEngine{}
	manager := core.NewSessionManager(dir)
	live := &core.SessionEngine{Session: &core.AgentSession{Session: manager, CompactAutoRefine: &core.CompactAutoRefineState{}}, GoalDriver: core.NewGoalDriver()}
	for i, message := range []string{"before build", "after build"} {
		branch := NewSessionFile(dir, nil, 0)
		branch.AppendMessage(json.RawMessage(fmt.Sprintf(`{"role":"user","content":%q,"timestamp":42}`, message)), "1970-01-01T00:00:00.042Z")
		if err := engine.RebuildSessionContext(branch.BranchFileEntries(), core.GoalBranchReloadSameTimeline); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if _, err := engine.Session(context.Background(), func(context.Context) (any, error) { return live, nil }); err != nil {
				t.Fatal(err)
			}
		}
		got := manager.ActiveContext().Messages
		wire, _ := json.Marshal(got)
		if len(got) != 1 || !strings.Contains(string(wire), message) {
			t.Fatalf("branch %q not adopted: %+v", message, got)
		}
	}
}

func TestSetSessionContextValidatesBeforeUnavailable(t *testing.T) {
	for _, state := range []struct {
		name             string
		busy, compacting bool
	}{
		{"busy", true, false}, {"compacting", false, true},
	} {
		t.Run(state.name, func(t *testing.T) {
			worker := &Worker{Core: &SessionCore{Busy: state.busy, Compacting: state.compacting}}
			setCreatedForTest(worker)
			response := worker.HandleSetSessionContext(json.RawMessage(`{"messages":[{"role":"user","content":"ok"},{"role":"bogus"}]}`))
			if response.Success || response.Error == nil || !strings.HasPrefix(*response.Error, "Invalid message 2:") {
				t.Fatalf("expected invalid message before unavailable state, got %+v", response)
			}
		})
	}
}
