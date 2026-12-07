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
