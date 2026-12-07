package daemon

import (
	"context"
	"testing"
)

func TestSessionHandlesPublishedAfterBuildCommit(t *testing.T) {
	engine := &AgentSessionEngine{}
	adopted := make(chan struct{})
	finish := make(chan struct{})
	done := make(chan error, 1)
	handles := &BuiltHandles{}
	go func() {
		_, err := engine.Session(context.Background(), func(context.Context) (any, error) {
			engine.AdoptHandles(handles)
			close(adopted)
			<-finish
			return handles, nil
		})
		done <- err
	}()
	<-adopted
	premature := engine.LiveHandles()
	close(finish)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if premature != nil {
		t.Fatal("handles visible before session build committed")
	}
	if engine.LiveHandles() != handles {
		t.Fatal("committed handles not visible")
	}
}
