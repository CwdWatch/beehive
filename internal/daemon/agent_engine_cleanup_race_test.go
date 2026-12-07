package daemon

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestFailedSessionBuildFinishesCleanupBeforeReleasingWaiters(t *testing.T) {
	engine := &AgentSessionEngine{}
	started := make(chan struct{})
	release := make(chan struct{})
	failure := errors.New("build failed")
	result := make(chan error, 1)
	go func() {
		_, err := engine.Session(context.Background(), func(context.Context) (any, error) {
			close(started)
			<-release
			return &struct{}{}, failure
		})
		result <- err
	}()
	<-started
	engine.buildMu.Lock()
	flight := engine.building
	engine.buildMu.Unlock()
	engine.stateMu.Lock()
	close(release)
	select {
	case <-flight.done:
		engine.stateMu.Unlock()
		<-result
		t.Fatal("build waiters released before failed handles were retired")
	case <-time.After(100 * time.Millisecond):
	}
	engine.stateMu.Unlock()
	if err := <-result; !errors.Is(err, failure) {
		t.Fatalf("build error = %v, want %v", err, failure)
	}
	<-flight.done
	if !errors.Is(flight.err, failure) {
		t.Fatalf("waiter error = %v, want %v", flight.err, failure)
	}
}
