package daemon

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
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

func TestTurnRunnerDoesNotCountForegroundTurnAsIgnoredWake(t *testing.T) {
	coreState := NewSessionCore("s")
	coreState.IgnoredBackgroundWakes = ignoredWakeLimit - 1
	done := make(chan TurnSettle, 1)
	coreState.Steering = []QueuedItem{{Message: "human", Priority: PriorityHuman, Done: done, Policy: TurnQueued}}
	inbox := core.NewMemorySessionInbox()
	inbox.Push(core.InboxNotice{Text: "unread"}, 1)
	engine, err := NewAgentSessionEngine(AgentEngineConfig{})
	if err != nil {
		t.Fatal(err)
	}
	engine.SetInbox(inbox)
	worker := &Worker{Core: coreState, Engine: engine}
	work := make(chan struct{}, 1)
	work <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	runner := TurnRunner{
		Core:   coreState,
		Mu:     &worker.Mu,
		Work:   work,
		Worker: worker,
		Execute: func(context.Context, Lane, []QueuedItem) TurnSettle {
			return TurnSettle{Kind: TurnCompleted}
		},
	}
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
	if coreState.IgnoredBackgroundWakes != 0 {
		t.Fatalf("foreground turn changed ignored wake count to %d", coreState.IgnoredBackgroundWakes)
	}
}

func TestSettleIdleRequeuesUnacceptedShutdownTail(t *testing.T) {
	core := NewSessionCore("s")
	core.Busy = true
	core.ShutdownRequested = true
	core.Steering = []QueuedItem{{Message: "already queued"}}
	queueKey := InboxLowPiggybackQueueKey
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

func TestIdlePassivationWindowStampsLastActivityAtPark(t *testing.T) {
	cwd := t.TempDir()
	agentDir := t.TempDir()
	settings := core.CreateSettingsManager(cwd, agentDir)
	if err := settings.SetIdleEvictionMinutes("2"); err != nil {
		t.Fatal(err)
	}
	coreState := NewSessionCore("s")
	coreState.CWD = cwd
	worker := NewWorker(WorkerConfig{AgentDir: agentDir}, nil)
	runner := TurnRunner{Core: coreState, Worker: worker, Mu: &sync.Mutex{}}
	before := uint64(time.Now().UnixMilli())
	window, armed := runner.idlePassivationWindow()
	if !armed {
		t.Fatal("idle passivation window was not armed")
	}
	if coreState.LastActivityMS < before {
		t.Fatalf("last activity = %d, want park time at or after %d", coreState.LastActivityMS, before)
	}
	if window <= 0 || window > 2*time.Minute {
		t.Fatalf("idle passivation window = %v, want a positive window within the configured two minutes", window)
	}
}
