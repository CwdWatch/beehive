package daemon

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestTurnRunnerPicksAndSettlesQueuedBatch(t *testing.T) {
	core := NewSessionCore("s")
	done := make(chan TurnSettle, 1)
	core.Steering = []QueuedItem{{Message: "hello", Priority: PriorityHuman, Done: done, Policy: TurnQueued}}
	work := make(chan struct{}, 1)
	work <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	runner := TurnRunner{Core: core, Mu: &sync.Mutex{}, Work: work, Execute: func(context.Context, Lane, []QueuedItem) TurnSettle { return TurnSettle{Kind: TurnCompleted} }}
	finished := make(chan struct{})
	go func() { runner.Run(ctx); close(finished) }()
	select {
	case result := <-done:
		if result.Kind != TurnCompleted {
			t.Fatalf("settle %v", result.Kind)
		}
	case <-time.After(time.Second):
		t.Fatal("turn did not settle")
	}
	cancel()
	<-finished
}
