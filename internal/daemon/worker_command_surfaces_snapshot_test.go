package daemon

import (
	"context"
	"testing"
	"time"
)

func TestModelSwitchReportsTranscriptPersistenceFailure(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{AgentDir: dir}, engine)
	store := NewSessionFile(dir, nil, 0)
	store.Path = t.TempDir()
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Store = store
	})
	controller := worker.workerModelSwitch(engine)
	if err := controller.PersistModelChange("provider", "model"); err == nil {
		t.Fatal("model change swallowed transcript persistence failure")
	}
}

func TestModelChangePersistenceWaitsForSessionLoop(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{AgentDir: dir}, engine)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Store = NewSessionFile(dir, nil, 0)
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
	done := make(chan error, 1)
	go func() { done <- worker.workerModelSwitch(engine).PersistModelChange("provider", "model") }()
	var early bool
	var persistErr error
	select {
	case persistErr = <-done:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	if !early {
		persistErr = <-done
	}
	cancel()
	<-loop.stopped
	if early {
		t.Fatal("model persistence bypassed session loop")
	}
	if persistErr != nil {
		t.Fatal(persistErr)
	}
}

func TestRLMChildrenGetterDoesNotBeginLiveObservation(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	host := NewSupervisorChildSessions(nil, "", "", "")
	engine.children = host
	callbacks := (&Worker{Engine: engine}).workerStateGetters()
	rows, err := callbacks.RLMChildren(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("RLM children = %d rows, want none", len(rows))
	}
	if got := host.observationRequests.Load(); got != 0 {
		t.Fatalf("live observations started = %d, want none", got)
	}
}
