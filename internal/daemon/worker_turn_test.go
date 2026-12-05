package daemon

import (
	"context"
	"reflect"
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

func TestSettleIdleRequeuesUnacceptedShutdownTail(t *testing.T) {
	core := NewSessionCore("s")
	core.Busy = true
	core.ShutdownRequested = true
	core.Steering = []QueuedItem{{Message: "already queued"}}
	queueKey := INBOX_LOW_PIGGYBACK_QUEUE_KEY
	batch := []QueuedItem{
		{Message: "accepted"},
		{Message: "restore"},
		{Message: "held notice", QueueKey: &queueKey},
	}
	runner := TurnRunner{Core: core, Mu: &sync.Mutex{}}
	if !runner.settleIdle(LaneSteering, batch, TurnSettle{acceptedRows: 1}) {
		t.Fatal("settled lane should remain queued")
	}
	if core.Busy {
		t.Fatal("settled worker remains busy")
	}
	want := []QueuedItem{{Message: "restore"}, {Message: "already queued"}}
	if !reflect.DeepEqual(core.Steering, want) {
		t.Fatalf("requeued items = %#v, want %#v", core.Steering, want)
	}
}

func TestPromptRequestPreservesBatchAndLane(t *testing.T) {
	first := QueuedItem{Message: "first", Images: []PromptImage{{Data: "abc", MIMEType: "image/png"}}, CustomMessage: []byte(`{"type":"heartbeat"}`)}
	later := QueuedItem{Message: "second"}
	request := promptRequest(first, []QueuedItem{later}, LaneFollowUp)
	if request.Message != "first" || request.Source != "user" || len(request.Batch) != 1 || request.Batch[0].Text != "second" {
		t.Fatalf("unexpected request: %+v", request)
	}
	if request.StreamingBehavior == nil || *request.StreamingBehavior != "follow_up" {
		t.Fatalf("unexpected lane: %+v", request.StreamingBehavior)
	}
	if string(request.CustomMessage) != `{"type":"heartbeat"}` || len(request.Images) != 1 {
		t.Fatalf("lost first-item metadata: %+v", request)
	}
}
