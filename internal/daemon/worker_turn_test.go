package daemon

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestTurnRunnerRetriesFailedStartCheckpointWithoutDuplicatingInput(t *testing.T) {
	dir := t.TempDir()
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session", RecoveryJournalPath: filepath.Join(dir, "journal")}, nil)
	journal, err := worker.recoveryJournalLocked()
	if err != nil {
		t.Fatal(err)
	}
	defer worker.closeRecoveryJournal()
	worker.recoveryJournalReady = true
	home := journal.home
	badHome := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(badHome, nil, 0600); err != nil {
		t.Fatal(err)
	}
	journal.home = badHome
	mailbox, err := openTestMailbox(filepath.Join(dir, "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	worker.mailbox = mailbox
	input := core.Input{ID: "pending", Kind: "queue", Lane: "steering", Message: []byte(`{}`)}
	if err := mailbox.Accept(&input); err != nil {
		t.Fatal(err)
	}
	done := make(chan TurnSettle, 1)
	worker.Core.setQueue(LaneSteering, []QueuedItem{{Message: "pending", InputID: input.ID, Priority: PriorityHuman, Done: done}})
	work := make(chan struct{}, 1)
	work <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	loop := newSessionLoop(ctx, worker.Core)
	retryReady, retryProceed := make(chan struct{}), make(chan struct{})
	attempts, executions := 0, 0
	runner := TurnRunner{Worker: worker, loop: loop, Work: work, BeforeExecute: func(Lane, []QueuedItem) error {
		attempts++
		if attempts == 2 {
			close(retryReady)
			<-retryProceed
			journal.home = home
		}
		return worker.checkpointTurnBoundary(&WorkerTurnInFlight{ID: "turn", InputIDs: []string{input.ID}}, "turn_started")
	}, Execute: func(context.Context, Lane, []QueuedItem) TurnSettle {
		executions++
		return TurnSettle{Kind: TurnCompleted}
	}}
	finished := make(chan error, 1)
	go func() { finished <- runner.Run(ctx) }()
	select {
	case <-retryReady:
	case err := <-finished:
		t.Fatalf("runner stopped instead of retrying: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("runner did not retry")
	}
	if executions != 0 || len(mailbox.Pending()) != 1 {
		t.Fatal("failed checkpoint started or lost input")
	}
	close(retryProceed)
	select {
	case result := <-done:
		if result.Kind != TurnCompleted {
			t.Fatalf("unexpected result: %+v", result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("retry did not finish")
	}
	cancel()
	<-finished
	if attempts != 2 || executions != 1 {
		t.Fatalf("attempts=%d executions=%d", attempts, executions)
	}
}

func TestTurnRunnerPicksAndSettlesQueuedBatch(t *testing.T) {
	core := NewSessionCore("s")
	done := make(chan TurnSettle, 1)
	core.setQueue(LaneSteering, []QueuedItem{{Message: "hello", Priority: PriorityHuman, Done: done, Policy: TurnQueued}})
	work := make(chan struct{}, 1)
	work <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	loop := newSessionLoop(ctx, core)
	runner := TurnRunner{loop: loop, Work: work, Execute: func(context.Context, Lane, []QueuedItem) TurnSettle { return TurnSettle{Kind: TurnCompleted} }}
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

func TestTurnRunnerDeliversGoalContinuationWhenInboxWakesPaused(t *testing.T) {
	state := NewSessionCore("s")
	state.IgnoredBackgroundWakes = ignoredWakeLimit
	done := make(chan TurnSettle, 1)
	state.setQueue(LaneFollowUp, []QueuedItem{{Message: "goal continuation", Priority: PriorityBackground, Policy: TurnInjected, Done: done}})
	work := make(chan struct{}, 1)
	work <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	loop := newSessionLoop(ctx, state)
	runner := TurnRunner{loop: loop, Work: work, Execute: func(context.Context, Lane, []QueuedItem) TurnSettle { return TurnSettle{Kind: TurnCompleted} }}
	finished := make(chan struct{})
	go func() { runner.Run(ctx); close(finished) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Error("goal continuation was stranded by inbox wake pause")
	}
	cancel()
	<-finished
}

func TestTurnRunnerDoesNotCountForegroundTurnAsIgnoredWake(t *testing.T) {
	coreState := NewSessionCore("s")
	coreState.IgnoredBackgroundWakes = ignoredWakeLimit - 1
	done := make(chan TurnSettle, 1)
	coreState.setQueue(LaneSteering, []QueuedItem{{Message: "human", Priority: PriorityHuman, Done: done, Policy: TurnQueued}})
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
	loop := newSessionLoop(ctx, coreState)
	runner := TurnRunner{
		loop:   loop,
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

func TestTurnRunnerCountsReminderIgnoredDespiteToolUse(t *testing.T) {
	for key, want := range map[string]uint32{InboxReminderQueueKey: 1, InboxArrivalQueueKey: 0} {
		coreState := NewSessionCore("s")
		done := make(chan TurnSettle, 1)
		coreState.setQueue(LaneSteering, []QueuedItem{{Message: "notice", Priority: PriorityBackground, QueueKey: inboxStringPtr(key), Policy: TurnInjected, Done: done}})
		inbox := core.NewMemorySessionInbox()
		inbox.Push(core.InboxNotice{Text: "unread"}, 1)
		engine, err := NewAgentSessionEngine(AgentEngineConfig{})
		if err != nil {
			t.Fatal(err)
		}
		engine.SetInbox(inbox)
		work := make(chan struct{}, 1)
		work <- struct{}{}
		ctx, cancel := context.WithCancel(context.Background())
		loop := newSessionLoop(ctx, coreState)
		runner := TurnRunner{loop: loop, Work: work, Worker: &Worker{Core: coreState, Engine: engine},
			Execute: func(context.Context, Lane, []QueuedItem) TurnSettle {
				_ = loop.Do(ctx, func(state *SessionCore) error { state.ToolUseCount++; return nil })
				return TurnSettle{Kind: TurnCompleted}
			}}
		finished := make(chan struct{})
		go func() { runner.Run(ctx); close(finished) }()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("turn did not settle")
		}
		cancel()
		<-finished
		if coreState.IgnoredBackgroundWakes != want {
			t.Errorf("%s wake that ran a tool: ignored wakes = %d, want %d", key, coreState.IgnoredBackgroundWakes, want)
		}
	}
}

func TestTurnRunnerHeldLowNoticeDoesNotReplaceTheQueuedInput(t *testing.T) {
	for message, wantRows := range map[string]int{"human": 1, "/compact": 0} {
		coreState := NewSessionCore("s")
		done := make(chan TurnSettle, 1)
		coreState.setQueue(LaneSteering, []QueuedItem{{Message: message, Priority: PriorityHuman, Done: done, Policy: TurnQueued}})
		inbox := core.NewMemorySessionInbox()
		inbox.Push(core.InboxNotice{Class: core.InboxClassAgentMessage, Text: "later", Meta: map[string]any{"priority": "low"}}, 1)
		engine, err := NewAgentSessionEngine(AgentEngineConfig{})
		if err != nil {
			t.Fatal(err)
		}
		engine.SetInbox(inbox)
		work := make(chan struct{}, 1)
		work <- struct{}{}
		ctx, cancel := context.WithCancel(context.Background())
		var got []QueuedItem
		runner := TurnRunner{loop: newSessionLoop(ctx, coreState), Work: work, Worker: &Worker{Core: coreState, Engine: engine},
			Execute: func(_ context.Context, _ Lane, batch []QueuedItem) TurnSettle {
				got = batch
				return TurnSettle{Kind: TurnCompleted}
			}}
		finished := make(chan struct{})
		go func() { runner.Run(ctx); close(finished) }()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("turn did not settle")
		}
		cancel()
		<-finished
		if len(got) != 1 || got[0].Message != message || len(got[0].parkedRows) != wantRows {
			t.Errorf("%q with a held low notice ran as %d items, first %q with %d rows ahead", message, len(got), got[0].Message, len(got[0].parkedRows))
		}
	}
}

func TestSettleIdlePublishesFinalRosterState(t *testing.T) {
	core := NewSessionCore("s")
	core.Busy = true
	queue := NewRosterPushQueue()
	worker := &Worker{Core: core, rosterPushes: queue}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	loop := newSessionLoop(ctx, core)
	runner := TurnRunner{loop: loop, Worker: worker}

	// An earlier event-driven flush may already have observed the busy state.
	queue.Push()
	if !queue.Next(make(chan struct{})) {
		t.Fatal("initial roster flush missing")
	}
	if _, err := runner.settleIdle(LaneSteering, nil, TurnSettle{Kind: TurnCompleted}); err != nil {
		t.Fatal(err)
	}
	if core.Busy || !queue.Pending() {
		t.Fatalf("settled busy=%v roster pending=%v", core.Busy, queue.Pending())
	}
}

func TestSettleIdleRequeuesUnacceptedShutdownTail(t *testing.T) {
	core := NewSessionCore("s")
	core.Busy = true
	core.ShutdownRequested = true
	core.setQueue(LaneSteering, []QueuedItem{{Message: "already queued"}})
	batch := []QueuedItem{
		{Message: "accepted"},
		{Message: "restore"},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	loop := newSessionLoop(ctx, core)
	runner := TurnRunner{loop: loop}
	more, err := runner.settleIdle(LaneSteering, batch, TurnSettle{acceptedRows: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !more {
		t.Fatal("settled lane should remain queued")
	}
	if core.Busy {
		t.Fatal("settled worker remains busy")
	}
	want := []QueuedItem{{Message: "restore"}, {Message: "already queued"}}
	if !reflect.DeepEqual(core.steeringItems(), want) {
		t.Fatalf("requeued items = %#v, want %#v", core.steeringItems(), want)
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
	loopCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	loop := newSessionLoop(loopCtx, coreState)
	runner := TurnRunner{Worker: worker, loop: loop}
	before := uint64(time.Now().UnixMilli())
	window, armed, err := runner.idlePassivationWindow()
	if err != nil {
		t.Fatal(err)
	}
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

func TestTurnRunnerContinuesQueuedWorkAfterFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind TurnSettleKind
	}{{"failed", TurnFailed}, {"aborted", TurnAborted}} {
		t.Run(tc.name, func(t *testing.T) {
			state := NewSessionCore("s")
			state.RetryAbortRequested = true
			state.InboxReadSincePickup = true
			state.ToolUseCount = 3
			state.RunningToolCalls["old"] = struct{}{}
			id := "admitted"
			done := make(chan TurnSettle, 1)
			state.setQueue(LaneSteering, []QueuedItem{{Message: "first", AdmissionID: &id}, {Message: "second", Done: done}})
			state.SteeringMode = "one-at-a-time"
			work := make(chan struct{}, 1)
			work <- struct{}{}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			loop := newSessionLoop(ctx, state)
			runner := TurnRunner{loop: loop, Work: work}
			runner.Execute = func(_ context.Context, _ Lane, items []QueuedItem) TurnSettle {
				if items[0].Message == "first" {
					if state.RetryAbortRequested || state.InboxReadSincePickup || state.ToolUsesAtPickup != 3 || len(state.RunningToolCalls) != 0 || state.CompactionActiveSince.IsZero() {
						t.Error("turn pickup did not reset bookkeeping or start the compaction clock")
					}
					if _, ok := state.RunningAdmissionIDs[id]; !ok {
						t.Error("admission is not registered at pickup")
					}
					return TurnSettle{Kind: tc.kind}
				}
				return TurnSettle{Kind: TurnCompleted}
			}
			finished := make(chan struct{})
			go func() { runner.Run(ctx); close(finished) }()
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Error("queued turn did not run after the previous turn settled")
			}
			cancel()
			<-finished
		})
	}
}

func TestTurnRunnerParksBusyWhenQueuedInputIsSuspended(t *testing.T) {
	state := NewSessionCore("s")
	state.Busy = true
	state.QueuedInputSuspended = true
	state.setQueue(LaneSteering, []QueuedItem{{Message: "queued"}})
	work := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	loop := newSessionLoop(ctx, state)
	runner := TurnRunner{loop: loop, Work: work}
	finished := make(chan struct{})
	go func() { runner.Run(ctx); close(finished) }()
	work <- struct{}{}
	work <- struct{}{} // The first wake has been processed.
	var busy bool
	var queued int
	_ = loop.Do(ctx, func(c *SessionCore) error { busy, queued = c.Busy, len(c.steeringItems()); return nil })
	cancel()
	<-finished
	if busy || queued != 1 {
		t.Fatalf("busy = %v, queued = %d; want false and 1", busy, queued)
	}
}

func TestTurnRunnerWaitsForCompactionBeforePickup(t *testing.T) {
	state := NewSessionCore("s")
	state.Compacting = true
	state.setQueue(LaneSteering, []QueuedItem{{Message: "queued"}})
	work := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pickedDuringCompaction := make(chan bool, 1)
	loop := newSessionLoop(ctx, state)
	runner := TurnRunner{loop: loop, Work: work, Execute: func(context.Context, Lane, []QueuedItem) TurnSettle {
		var compacting bool
		_ = loop.Do(ctx, func(c *SessionCore) error { compacting = c.Compacting; return nil })
		pickedDuringCompaction <- compacting
		return TurnSettle{Kind: TurnCompleted}
	}}
	finished := make(chan struct{})
	go func() { runner.Run(ctx); close(finished) }()
	work <- struct{}{}
	work <- struct{}{} // Receiving the second wake proves the first was processed.
	_ = loop.Do(ctx, func(c *SessionCore) error { c.Compacting = false; return nil })
	work <- struct{}{}
	select {
	case compacting := <-pickedDuringCompaction:
		if compacting {
			t.Error("picked queued input during compaction")
		}
	case <-time.After(time.Second):
		t.Error("queued input did not run after compaction")
	}
	cancel()
	<-finished
}

func TestTurnRunnerDequeuesOnSessionLoop(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	core := NewSessionCore("session")
	core.Enqueue(LaneFollowUp, QueuedItem{Message: "queued"})
	loop := newSessionLoop(ctx, core)
	started, release, held := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() { held <- loop.Do(ctx, func(*SessionCore) error { close(started); <-release; return nil }) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("session loop did not start command")
	}
	called := make(chan struct{}, 1)
	work := make(chan struct{}, 1)
	work <- struct{}{}
	runner := &TurnRunner{loop: loop, Work: work, Execute: func(context.Context, Lane, []QueuedItem) TurnSettle {
		called <- struct{}{}
		return TurnSettle{Kind: TurnCompleted}
	}}
	done := make(chan struct{})
	go func() { runner.Run(ctx); close(done) }()
	var early bool
	select {
	case <-called:
		early = true
	case <-time.After(2 * time.Second):
	}
	close(release)
	if err := <-held; err != nil {
		t.Fatal(err)
	}
	if !early {
		select {
		case <-called:
		case <-time.After(5 * time.Second):
			cancel()
			<-done
			t.Fatal("turn did not execute after loop was released")
		}
	}
	cancel()
	<-done
	if early {
		t.Fatal("turn dequeued outside the session loop")
	}
}

func TestTurnRunnerSettlesOnSessionLoop(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	core := NewSessionCore("session")
	core.Enqueue(LaneFollowUp, QueuedItem{Message: "queued"})
	loop := newSessionLoop(ctx, core)
	executing, finish, settled := make(chan struct{}), make(chan struct{}), make(chan struct{}, 1)
	work := make(chan struct{}, 1)
	work <- struct{}{}
	runner := &TurnRunner{loop: loop, Work: work,
		Execute: func(context.Context, Lane, []QueuedItem) TurnSettle {
			close(executing)
			<-finish
			return TurnSettle{Kind: TurnCompleted}
		},
		AfterExecute: func(Lane, []QueuedItem, TurnSettle, bool) error { settled <- struct{}{}; return nil },
	}
	done := make(chan struct{})
	go func() { runner.Run(ctx); close(done) }()
	select {
	case <-executing:
	case <-ctx.Done():
		t.Fatal("turn did not start")
	}
	started, release, held := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() { held <- loop.Do(ctx, func(*SessionCore) error { close(started); <-release; return nil }) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("session loop did not start command")
	}
	close(finish)
	var early bool
	select {
	case <-settled:
		early = true
	case <-time.After(2 * time.Second):
	}
	close(release)
	if err := <-held; err != nil {
		t.Fatal(err)
	}
	if !early {
		select {
		case <-settled:
		case <-time.After(5 * time.Second):
			cancel()
			<-done
			t.Fatal("turn did not settle after loop was released")
		}
	}
	cancel()
	<-done
	if early {
		t.Fatal("turn settled outside the session loop")
	}
}
