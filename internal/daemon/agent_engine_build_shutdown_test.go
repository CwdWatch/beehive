package daemon

import (
	"context"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

func TestCloseCancelsInFlightSessionBuild(t *testing.T) {
	engine := &AgentSessionEngine{}
	started := make(chan struct{})
	release := make(chan struct{})
	engine.SetCoreSessionFactory(nil, func(ctx context.Context, _ types.Model) (any, error) {
		close(started)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return nil, context.Canceled
		}
	})
	built := make(chan error, 1)
	go func() { built <- engine.EnsureCoreSessionAsync(context.Background(), types.Model{}) }()
	<-started
	closed := make(chan struct{})
	go func() { engine.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(200 * time.Millisecond):
		close(release)
		<-closed
		t.Fatal("Close did not cancel the in-flight build")
	}
	if err := <-built; err != context.Canceled {
		t.Fatalf("build error = %v, want canceled", err)
	}
}

func TestCanceledBuildCannotAdoptOrPublishReturnedSession(t *testing.T) {
	engine := &AgentSessionEngine{}
	started := make(chan struct{})
	adopted := false
	engine.SetCoreSessionFactory(nil, func(ctx context.Context, _ types.Model) (any, error) {
		close(started)
		<-ctx.Done()
		return &struct{}{}, nil
	})
	engine.SetCoreSessionAdopter(func(any) error { adopted = true; return nil })
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- engine.EnsureCoreSessionAsync(ctx, types.Model{}) }()
	<-started
	cancel()
	if err := <-result; err != context.Canceled {
		t.Fatalf("build error = %v, want context.Canceled", err)
	}
	if adopted || engine.session != nil {
		t.Fatalf("canceled build adopted = %v, session = %v", adopted, engine.session)
	}
}

func TestWorkerShutdownDoesNotPublishSessionDuringAdoption(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan context.Context, 1)
	adopting := make(chan struct{})
	release := make(chan struct{})
	engine.SetCoreSessionFactory(nil, func(ctx context.Context, _ types.Model) (any, error) {
		started <- ctx
		return &struct{}{}, nil
	})
	engine.SetCoreSessionAdopter(func(any) error { close(adopting); <-release; return nil })
	result := make(chan error, 1)
	go func() { result <- engine.EnsureCoreSessionAsync(context.Background(), types.Model{}) }()
	buildCtx := <-started
	<-adopting
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
	worker.Core.Created = true
	shutdown := make(chan DaemonResponse, 1)
	go func() { shutdown <- worker.HandleShutdown(context.Background(), nil) }()
	select {
	case <-buildCtx.Done():
	case <-time.After(time.Second):
		close(release)
		t.Fatal("shutdown did not cancel build")
	}
	close(release)
	if response := <-shutdown; !response.Success {
		t.Fatalf("shutdown: %+v", response)
	}
	if err := <-result; err == nil {
		t.Fatal("canceled build succeeded")
	}
	if engine.session != nil {
		t.Fatal("shutdown published a session after disposal")
	}
}
