package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestConsumedDirectKernelNoticeWithdrawsMailboxInput(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	mailbox, err := core.OpenMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	worker.mailbox = mailbox
	if err := worker.AdmitKernelNotice(core.BashCompletionNotice(42, "fixture", 0), nil); err != nil {
		t.Fatal(err)
	}
	id := worker.Core.steeringItems()[0].InputID
	if err := worker.WithdrawBashCompletion(nil, nil, core.BashConsumedNotice{PID: 42, Command: "fixture"}); err != nil {
		t.Fatal(err)
	}
	if !mailbox.Withdrawn(id) {
		t.Fatal("consumed direct kernel notice remained in mailbox")
	}
}

func TestAutonomousAdmissionRejectedWhilePurgeInProgress(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	mailbox, err := core.OpenMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	worker.mailbox = mailbox
	gate := &AutonomousContinuationGate{}
	entered, release := make(chan struct{}), make(chan struct{})
	gate.SetHooks(nil, func() error { close(entered); <-release; return nil })
	finished := make(chan error, 1)
	go func() { finished <- gate.Clear() }()
	<-entered
	epoch := gate.currentEpoch()
	err = worker.admitAutonomousFollowUp(worker.replacementGeneration.Load(), "stale", func() bool { return gate.validEpoch(epoch) })
	close(release)
	if clearErr := <-finished; clearErr != nil {
		t.Fatal(clearErr)
	}
	if err == nil || len(worker.Core.followUpItems()) != 0 || len(mailbox.Pending()) != 0 {
		t.Fatalf("admission during purge was not rejected: %v", err)
	}
}

func TestAutonomousPurgeRejectsPreviouslyTakenAdmission(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	mailbox, err := core.OpenMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	worker.mailbox = mailbox
	gate := &AutonomousContinuationGate{}
	gate.SetBackgroundBashProbe(func() int { return 1 })
	gate.Hold("stale")
	_, text, _, epoch, ok := gate.takeOwed()
	if !ok {
		t.Fatal("expected held work")
	}
	if err := gate.Clear(); err != nil {
		t.Fatal(err)
	}
	if err := worker.admitAutonomousFollowUp(worker.replacementGeneration.Load(), text, func() bool { return gate.currentEpoch() == epoch }); err == nil {
		t.Fatal("stale autonomous admission was accepted")
	}
	if len(worker.Core.followUpItems()) != 0 || len(mailbox.Pending()) != 0 {
		t.Fatal("stale autonomous input was queued or persisted")
	}
}

func TestKernelNoticeRechecksClosedStateOnSessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	mailbox, err := core.OpenMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	worker.mailbox = mailbox
	engine := &AgentSessionEngine{}
	entered, releaseGuard := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(releaseGuard) })
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	loopCtx, stopLoop := context.WithCancel(context.Background())
	guardCalls := 0
	loop := newGuardedSessionLoop(loopCtx, worker.Core, func(fn func()) {
		guardCalls++
		if guardCalls > 1 {
			close(entered)
			<-releaseGuard
		}
		fn()
	})
	worker.sessionMu.Lock()
	worker.sessionLoop, worker.sessionRefs = loop, 1
	worker.sessionMu.Unlock()
	defer func() { unblock(); stopLoop(); <-loop.stopped }()
	result := make(chan error, 1)
	go func() { result <- worker.AdmitKernelNotice(core.BashCompletionNotice(42, "fixture", 0), engine) }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("admission did not reach session loop")
	}
	engine.publishedCoreState.Store(&CoreSessionState{state: coreClosed})
	unblock()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("admission did not finish")
	}
	if len(mailbox.Pending()) != 0 || loop.Snapshot().SteeringCount != 0 {
		t.Fatal("closed engine notice was admitted")
	}
}

func TestGoalAdmissionEventCannotFollowReplacement(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	worker.Core.Generation = "old"
	mailbox, err := core.OpenMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	worker.mailbox = mailbox
	events, _, unsubscribe := worker.Events.SubscribeFrom()
	defer unsubscribe()
	entered, releaseGuard := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(releaseGuard) })
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	loopCtx, stopLoop := context.WithCancel(context.Background())
	guardCalls := 0
	loop := newGuardedSessionLoop(loopCtx, worker.Core, func(fn func()) {
		guardCalls++
		fn()
		if guardCalls == 2 {
			close(entered)
			<-releaseGuard
		}
	})
	worker.sessionMu.Lock()
	worker.sessionLoop, worker.sessionRefs = loop, 1
	worker.sessionMu.Unlock()
	defer func() { unblock(); stopLoop(); <-loop.stopped }()
	goal := json.RawMessage(`{"status":"active"}`)
	result := make(chan error, 1)
	go func() { result <- worker.AdmitGoalFollowUp(GoalTurnEndWork{Text: "continue", GoalUpdate: &goal}) }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("goal admission did not reach session boundary")
	}
	worker.Core.Generation = "new"
	worker.replacementGeneration.Add(1)
	unblock()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("goal admission did not finish")
	}
	if loop.Snapshot().LastEventSequence == 0 {
		return
	}
	select {
	case frame := <-events:
		var envelope struct {
			Meta struct {
				Cursor struct {
					Generation string `json:"generation"`
				} `json:"cursor"`
			} `json:"meta"`
		}
		if err := json.Unmarshal(frame.Payload, &envelope); err != nil {
			t.Fatal(err)
		}
		if envelope.Meta.Cursor.Generation != "old" {
			t.Fatalf("goal event reached replacement: %s", frame.Payload)
		}
	case <-ctx.Done():
		t.Fatal("goal event was not emitted")
	}
}

func TestKernelAndGoalAdmissionDoNotWaitForWorkerLock(t *testing.T) {
	for _, kind := range []string{"kernel", "goal", "budget"} {
		t.Run(kind, func(t *testing.T) {
			worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
			mailbox, err := core.OpenMailbox(filepath.Join(t.TempDir(), "mailbox"))
			if err != nil {
				t.Fatal(err)
			}
			defer mailbox.Close()
			worker.mailbox = mailbox
			worker.Core.Busy = kind == "kernel"
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			loopCtx, stopLoop := context.WithCancel(context.Background())
			loop := newSessionLoop(loopCtx, worker.Core)
			worker.sessionMu.Lock()
			worker.sessionLoop, worker.sessionRefs = loop, 1
			worker.sessionMu.Unlock()
			defer func() { stopLoop(); <-loop.stopped }()
			worker.Mu.Lock()
			locked := true
			defer func() {
				if locked {
					worker.Mu.Unlock()
				}
			}()
			result := make(chan error, 1)
			go func() {
				if kind == "kernel" {
					result <- worker.AdmitKernelNotice(core.BashCompletionNotice(42, "fixture", 0), nil)
					return
				}
				result <- worker.AdmitGoalFollowUp(GoalTurnEndWork{Text: "continue", BudgetLimit: kind == "budget"})
			}()
			select {
			case err := <-result:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("admission waited for worker lock")
			}
			snapshot := loop.Snapshot()
			if len(mailbox.Pending()) != 1 || kind == "goal" && snapshot.FollowUpCount != 1 || kind != "goal" && snapshot.SteeringCount != 1 {
				t.Fatal("input was not durably admitted to its lane")
			}
			worker.Mu.Unlock()
			locked = false
		})
	}
}

func TestDrainedInboxNoticeRejectsReplacedEngine(t *testing.T) {
	oldInbox := core.NewMemorySessionInbox()
	oldEngine := &AgentSessionEngine{inbox: oldInbox}
	newEngine := &AgentSessionEngine{inbox: core.NewMemorySessionInbox()}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, newEngine)
	worker.Core.setQueue(LaneSteering, []QueuedItem{{Message: "arrival", QueueKey: inboxStringPtr(InboxArrivalQueueKey)}})
	if worker.WithdrawDrainedInboxNotice(oldEngine, oldInbox) {
		t.Fatal("old engine withdrew replacement inbox row")
	}
	if len(worker.Core.steeringItems()) != 1 {
		t.Fatal("replacement queue was changed")
	}
}

func TestDrainedInboxNoticeDoesNotWaitForWorkerLock(t *testing.T) {
	inbox := core.NewMemorySessionInbox()
	engine := &AgentSessionEngine{inbox: inbox}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, engine)
	worker.Core.setQueue(LaneSteering, []QueuedItem{{Message: "arrival", QueueKey: inboxStringPtr(InboxArrivalQueueKey)}})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	loopCtx, stopLoop := context.WithCancel(context.Background())
	loop := newSessionLoop(loopCtx, worker.Core)
	worker.sessionMu.Lock()
	worker.sessionLoop, worker.sessionRefs = loop, 1
	worker.sessionMu.Unlock()
	defer func() { stopLoop(); <-loop.stopped }()
	worker.Mu.Lock()
	locked := true
	defer func() {
		if locked {
			worker.Mu.Unlock()
		}
	}()
	result := make(chan bool, 1)
	go func() { result <- worker.WithdrawDrainedInboxNotice(engine, inbox) }()
	select {
	case changed := <-result:
		if !changed {
			t.Fatal("inbox row was not withdrawn")
		}
	case <-ctx.Done():
		t.Fatal("inbox withdrawal waited for worker lock")
	}
	if loop.Snapshot().SteeringCount != 0 {
		t.Fatal("drained inbox row remains queued")
	}
	worker.Mu.Unlock()
	locked = false
}

func TestAutonomousFollowUpDoesNotWaitForWorkerLock(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	mailbox, err := core.OpenMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	worker.mailbox = mailbox
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	loopCtx, stopLoop := context.WithCancel(context.Background())
	loop := newSessionLoop(loopCtx, worker.Core)
	worker.sessionMu.Lock()
	worker.sessionLoop, worker.sessionRefs = loop, 1
	worker.sessionMu.Unlock()
	defer func() { stopLoop(); <-loop.stopped }()
	worker.Mu.Lock()
	locked := true
	defer func() {
		if locked {
			worker.Mu.Unlock()
		}
	}()
	result := make(chan error, 1)
	go func() { result <- worker.AdmitAutonomousFollowUp("continue") }()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("autonomous admission waited for worker lock")
	}
	if loop.Snapshot().FollowUpCount != 1 || len(mailbox.Pending()) != 1 {
		t.Fatal("autonomous input was not admitted")
	}
	worker.Mu.Unlock()
	locked = false
}

func TestAutonomousFollowUpRefusesFailedMailbox(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	mailbox, err := core.OpenMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	worker.mailbox = mailbox
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	if err := worker.AdmitAutonomousFollowUp("continue"); err == nil {
		t.Fatal("mailbox failure was swallowed")
	}
	if len(worker.Core.followUpItems()) != 0 {
		t.Fatal("autonomous continuation admitted after mailbox failure")
	}
}

func TestKernelNoticeRefusesFailedMailbox(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	mailbox, err := core.OpenMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	worker.mailbox = mailbox
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	if err := worker.AdmitKernelNotice(core.BashCompletionNotice(42, "fixture", 0), nil); err == nil {
		t.Fatal("mailbox failure was swallowed")
	}
	if len(worker.Core.steeringItems()) != 0 {
		t.Fatal("kernel notice was queued after mailbox failure")
	}
}

func TestWithdrawBashCompletionClearsNoteOnlyWhenIdleQueueEmpties(t *testing.T) {
	for _, tc := range []struct {
		name        string
		busy        bool
		otherQueued bool
	}{
		{name: "idle"},
		{name: "busy", busy: true},
		{name: "other queued work", otherQueued: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			notes := &core.RlmProgressNotes{}
			notes.Note("waiting for background work", 100000)
			engine := &AgentSessionEngine{}
			engine.AdoptHandles(&core.SessionEngine{RlmProgressNotes: notes})
			worker := NewWorker(WorkerConfig{}, engine)
			worker.Core.Busy = tc.busy
			notice := core.BashConsumedNotice{PID: 42, Command: "fixture"}
			row, err := json.Marshal(map[string]any{"customType": core.ASYNC_BASH_COMPLETION_CUSTOM_TYPE, "details": map[string]any{"pid": notice.PID, "command": notice.Command}})
			if err != nil {
				t.Fatal(err)
			}
			worker.Core.Enqueue(LaneFollowUp, QueuedItem{CustomMessage: row})
			if tc.otherQueued {
				worker.Core.Enqueue(LaneSteering, QueuedItem{Message: "next prompt"})
			}
			worker.WithdrawBashCompletion(nil, engine, notice)
			if len(worker.Core.followUpItems()) != 0 {
				t.Fatal("completion was not withdrawn")
			}
			if got, want := notes.LatestNote() != nil, tc.busy || tc.otherQueued; got != want {
				t.Fatalf("progress note present = %t, want %t", got, want)
			}
		})
	}
}

func TestRecoveryCheckpointsDoNotWaitForWorkerLock(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session", RecoveryJournalPath: filepath.Join(t.TempDir(), "journal")}, nil)
	worker.Core.QueuedInputSuspended = true
	worker.recoveryJournalReady = true
	journal, err := worker.recoveryJournalLocked()
	if err != nil {
		t.Fatal(err)
	}
	defer worker.closeRecoveryJournal()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	loopCtx, stopLoop := context.WithCancel(context.Background())
	loop := newSessionLoop(loopCtx, worker.Core)
	worker.sessionMu.Lock()
	worker.sessionLoop, worker.sessionRefs = loop, 1
	worker.sessionMu.Unlock()
	defer func() { stopLoop(); <-loop.stopped }()
	worker.Mu.Lock()
	locked := true
	defer func() {
		if locked {
			worker.Mu.Unlock()
		}
	}()
	result := make(chan error, 1)
	go func() {
		if err := worker.checkpointTurnBoundary(&WorkerTurnInFlight{ID: "turn"}, "turn_started"); err != nil {
			result <- err
			return
		}
		result <- worker.checkpointQueueRecovery(QueueCheckpoint{Operation: "queue_suspended"})
	}()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("recovery checkpoint waited for worker lock")
	}
	record := journal.latest["session"]
	if record.InFlight == nil || record.InFlight.ID != "turn" || record.QueueSuspended == nil || !*record.QueueSuspended {
		t.Fatalf("checkpoint = %+v", record)
	}
	worker.Mu.Unlock()
	locked = false
}

func TestQueueMutationDoesNotWaitForWorkerLock(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	mailbox, err := core.OpenMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	worker.mailbox = mailbox
	item := QueuedItem{Message: "original", QueueVisible: true}
	if _, err := worker.acceptQueueInputLocked(&item, LaneSteering); err != nil {
		t.Fatal(err)
	}
	worker.Core.setQueue(LaneSteering, []QueuedItem{item})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	loopCtx, stopLoop := context.WithCancel(context.Background())
	loop := newSessionLoop(loopCtx, worker.Core)
	worker.sessionMu.Lock()
	worker.sessionLoop, worker.sessionRefs = loop, 1
	worker.sessionMu.Unlock()
	defer func() { stopLoop(); <-loop.stopped }()
	worker.Mu.Lock()
	locked := true
	defer func() {
		if locked {
			worker.Mu.Unlock()
		}
	}()
	result := make(chan error, 1)
	go func() {
		status, changed, err := worker.mutateQueueLane(LaneSteering, 0, "original", map[string]any{"text": "updated"}, "replace")
		if err == nil && (status != "applied" || !changed) {
			err = fmt.Errorf("mutation status %q changed=%t", status, changed)
		}
		result <- err
	}()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("queue mutation waited for worker lock")
	}
	if got := loop.Snapshot().sessionActions().Steering; len(got) != 1 || got[0] != "updated" {
		t.Fatalf("queue = %v", got)
	}
	pending := mailbox.Pending()
	if len(pending) != 1 || !strings.Contains(string(pending[0].Message), "updated") {
		t.Fatalf("mailbox = %+v", pending)
	}
	worker.Mu.Unlock()
	locked = false
}

func TestQueueMoveRequiresAnIntegerDirection(t *testing.T) {
	for _, tc := range []struct{ direction, want string }{{"1.9", "first"}, {"1.0", "first"}, {"1e0", "first"}, {"1", "second"}} {
		t.Run(tc.direction, func(t *testing.T) {
			worker := NewWorker(WorkerConfig{}, nil)
			setCreatedForTest(worker)
			worker.Core.setQueue(LaneSteering, []QueuedItem{{Message: "first"}, {Message: "second"}})
			reply := worker.DispatchCommand(context.Background(), "mutate_queued_message", json.RawMessage(`{"lane":"steering","index":0,"expectedText":"first","mutation":{"type":"move","direction":`+tc.direction+`}}`))
			if !reply.Success || worker.Snapshot().steeringItems()[0].Message != tc.want {
				t.Fatalf("direction %s: queue=%+v, response=%+v", tc.direction, worker.Snapshot().steeringItems(), reply)
			}
		})
	}
}

func TestQueuePriorityPreservesEqualFIFOAndExistingOrder(t *testing.T) {
	queue := []QueuedItem{{Message: "a", Priority: PriorityPinned}, {Message: "b", Priority: PriorityBackground}, {Message: "c", Priority: PriorityBackground}}
	queue = EnqueuePriority(queue, QueuedItem{Message: "d", Priority: PriorityHuman})
	got := []string{queue[0].Message, queue[1].Message, queue[2].Message, queue[3].Message}
	want := []string{"a", "d", "b", "c"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}
func TestRestoredTurnPolicyUsesPreparationOnlyForDirect(t *testing.T) {
	var payload json.RawMessage = []byte(`{"executionPolicy":{"nextTurnContextTiming":"preparation"}}`)
	if restoredTurnPolicy(payload) != TurnDirect {
		t.Fatal("expected direct policy")
	}
	if restoredTurnPolicy([]byte(`{}`)) != TurnQueued {
		t.Fatal("expected queued default")
	}
}

func TestGatherDeliveryBatchRespectsClassAndCustomBoundary(t *testing.T) {
	core := NewSessionCore("s")
	core.setQueue(LaneSteering, []QueuedItem{{Message: "a", Priority: PriorityHuman, Policy: TurnQueued}, {Message: "b", Priority: PriorityHuman, Policy: TurnQueued}, {Message: "custom", Priority: PriorityHuman, Policy: TurnQueued, CustomMessage: []byte(`{"role":"custom","customType":"x"}`)}, {Message: "d", Priority: PriorityHuman, Policy: TurnQueued}})
	batch := gatherDeliveryBatch(core, LaneSteering)
	if len(batch) != 2 || batch[0].Message != "a" || batch[1].Message != "b" {
		t.Fatalf("unexpected batch: %#v", batch)
	}
	next := gatherDeliveryBatch(core, LaneSteering)
	if len(next) != 1 || next[0].Message != "custom" {
		t.Fatalf("custom item should be solo: %#v", next)
	}
}

func TestGatherDeliveryBatchStopsAtSessionCommand(t *testing.T) {
	core := NewSessionCore("s")
	core.SteeringMode = "all"
	core.setQueue(LaneSteering, []QueuedItem{
		{Message: "before", Policy: TurnQueued},
		{Message: "/goal status", Policy: TurnQueued},
		{Message: "after", Policy: TurnQueued},
	})
	got := gatherDeliveryBatch(core, LaneSteering)
	if len(got) != 1 || got[0].Message != "before" {
		t.Fatalf("command must terminate same-class batch: %#v", got)
	}
	got = gatherDeliveryBatch(core, LaneSteering)
	if len(got) != 1 || got[0].Message != "/goal status" {
		t.Fatalf("session command must run solo: %#v", got)
	}
}

func TestParsePromptImagesKeepsPresentEmptyPayloadFields(t *testing.T) {
	got := parsePromptImages(json.RawMessage(`{"images":[{"type":"image","data":"","mimeType":""},{"type":"image","mimeType":"x"},{"type":"text","data":"x","mimeType":"y"}]}`))
	if len(got) != 1 || got[0] != (PromptImage{}) {
		t.Fatalf("unexpected parsed images: %#v", got)
	}
}

func TestGoalFollowUpRefusesFailedMailbox(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	mailbox, err := core.OpenMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	worker.mailbox = mailbox
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	worker.AdmitGoalFollowUp(GoalTurnEndWork{Text: "goal continuation"})
	if len(worker.Core.followUpItems()) != 0 {
		t.Fatalf("goal admitted after mailbox failure: %+v", worker.Core.followUpItems())
	}
}

func TestGoalFollowUpPreservesRequestPayloadAndBudgetLane(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	goal := json.RawMessage(`{"status":"active"}`)
	custom := json.RawMessage(`{"role":"custom","customType":"goal"}`)
	image := json.RawMessage(`{"type":"image","data":"abc","mimeType":"image/png"}`)
	worker.AdmitGoalFollowUp(GoalTurnEndWork{
		Request:    PromptRequest{Message: "continue", CustomMessage: custom, Images: []json.RawMessage{image}},
		GoalUpdate: &goal, BudgetLimit: true,
	})
	if len(worker.Core.steeringItems()) != 1 || len(worker.Core.followUpItems()) != 0 {
		t.Fatalf("budget follow-up lane: steering=%d follow-up=%d", len(worker.Core.steeringItems()), len(worker.Core.followUpItems()))
	}
	item := worker.Core.steeringItems()[0]
	if item.Message != "continue" || string(item.CustomMessage) != string(custom) || len(item.Images) != 1 || item.Images[0].Data != "abc" {
		t.Fatalf("goal follow-up payload was not preserved: %#v", item)
	}
}

func TestInboxArrivalCountsAllUnreadNotices(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	inbox := core.NewMemorySessionInbox()
	engine := &AgentSessionEngine{inbox: inbox}
	inbox.Push(core.InboxNotice{Class: core.InboxClassHeartbeat, Text: "already waiting"}, 1)
	if _, err := worker.AdmitInboxNotice(inbox, engine, core.InboxNotice{Class: core.InboxClassAgentMessage, Text: "new"}, LaneSteering, nil); err != nil {
		t.Fatal(err)
	}
	if queue := worker.Core.steeringItems(); len(queue) != 1 || !strings.Contains(queue[0].Message, "; 2 unread.") {
		t.Fatalf("wake did not count the existing heartbeat: %+v", queue)
	}
}

func TestInboxNoticeWithoutWakePersistsWithoutQueueRow(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	inbox := core.NewMemorySessionInbox()
	engine := &AgentSessionEngine{inbox: inbox}
	_, err := worker.AdmitInboxNoticeWithoutWake(inbox, engine, core.InboxNotice{Class: core.InboxClassAgentMessage, Text: "advisory", Meta: map[string]any{"priority": "low"}}, LaneSteering, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(inbox.WaitingMessages()) != 1 || len(worker.Core.steeringItems()) != 0 || len(worker.Core.followUpItems()) != 0 {
		t.Fatalf("no-wake admission changed wrong state: inbox=%d steering=%d follow-up=%d", len(inbox.WaitingMessages()), len(worker.Core.steeringItems()), len(worker.Core.followUpItems()))
	}
}

func TestInboxReminderAdmissionDoesNotWaitForWorkerLock(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	inbox := core.NewMemorySessionInbox()
	inbox.Push(core.InboxNotice{Class: core.InboxClassAgentMessage, Text: "urgent", Meta: map[string]any{"priority": "high"}}, 1)
	engine := &AgentSessionEngine{inbox: inbox}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	loopCtx, stopLoop := context.WithCancel(context.Background())
	loop := newSessionLoop(loopCtx, worker.Core)
	worker.sessionMu.Lock()
	worker.sessionLoop, worker.sessionRefs = loop, 1
	worker.sessionMu.Unlock()
	defer func() { stopLoop(); <-loop.stopped }()
	worker.Mu.Lock()
	locked := true
	defer func() {
		if locked {
			worker.Mu.Unlock()
		}
	}()
	done := make(chan struct{})
	go func() { worker.AdmitInboxReminder(inbox, engine); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("reminder admission waited for worker lock")
	}
	if got := loop.Snapshot().SteeringCount; got != 1 {
		t.Fatalf("reminder queue count = %d", got)
	}
	worker.Mu.Unlock()
	locked = false
}

func TestInboxReminderAdmissionCoalescesAndPreservesUnreadMail(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	inbox := core.NewMemorySessionInbox()
	inbox.Push(core.InboxNotice{Class: core.InboxClassAgentMessage, Text: "urgent", Meta: map[string]any{"priority": "high"}}, 1)
	engine := &AgentSessionEngine{inbox: inbox}
	worker.AdmitInboxReminder(inbox, engine)
	worker.AdmitInboxReminder(inbox, engine)
	if len(worker.Core.steeringItems()) != 1 || worker.Core.steeringItems()[0].QueueKey == nil || *worker.Core.steeringItems()[0].QueueKey != InboxReminderQueueKey {
		t.Fatalf("reminder rows did not coalesce: %#v", worker.Core.steeringItems())
	}
	if got := len(inbox.WaitingMessages()); got != 1 {
		t.Fatalf("reminder admission consumed unread inbox messages: %d", got)
	}
}

func TestQueuedBashCompletionNoticeCount(t *testing.T) {
	core := NewSessionCore("s")
	core.setQueue(LaneSteering, []QueuedItem{{CustomMessage: []byte(`{"customType":"async_bash_completion"}`)}, {CustomMessage: []byte(`{"customType":"other"}`)}})
	core.setQueue(LaneFollowUp, []QueuedItem{{CustomMessage: []byte(`{"customType":"async_bash_completion"}`)}})
	if got := QueuedBashCompletionNotices(core); got != 2 {
		t.Fatalf("got %d queued bash completions, want 2", got)
	}
}

func TestTakeHeldLowNoticeRequiresLowInbox(t *testing.T) {
	if got := TakeHeldLowNotice(nil, TurnQueued, nil); got != nil {
		t.Fatalf("nil inbox produced notice: %#v", got)
	}
	inbox := core.NewMemorySessionInbox()
	inbox.Push(core.InboxNotice{Class: core.InboxClassAgentMessage, Text: "low", Meta: map[string]any{"priority": "low"}}, 1)
	got := TakeHeldLowNotice(inbox, TurnQueued, nil)
	if got == nil || got.QueueKey == nil || *got.QueueKey != InboxLowPiggybackQueueKey {
		t.Fatalf("low inbox notice not attached: %#v", got)
	}
	if got.Priority != PriorityBackground || got.Policy != TurnQueued {
		t.Fatalf("low inbox notice metadata: %#v", got)
	}
}

func TestQueuePriorityWireUsesSnakeCaseAndUnknownBackground(t *testing.T) {
	var priority QueuePriority
	if err := json.Unmarshal([]byte(`"future"`), &priority); err != nil || priority != PriorityBackground {
		t.Fatalf("unknown priority %v %v", priority, err)
	}
	encoded, err := json.Marshal(PriorityPinned)
	if err != nil || string(encoded) != `"pinned"` {
		t.Fatalf("encoded %s %v", encoded, err)
	}
}

func TestQueueMutationMethodsAdvanceRevision(t *testing.T) {
	c := NewSessionCore("session")
	before := c.queueRevision
	c.Enqueue(LaneSteering, QueuedItem{Message: "first"})
	if c.queueRevision == before || len(c.steeringItems()) != 1 || c.steeringItems()[0].Message != "first" {
		t.Fatalf("enqueue: %+v", c)
	}
	before = c.queueRevision
	batch := gatherDeliveryBatch(c, LaneSteering)
	if c.queueRevision == before || len(batch) != 1 || batch[0].Message != "first" || len(c.steeringItems()) != 0 {
		t.Fatalf("pickup: %+v / %+v", batch, c)
	}
	before = c.queueRevision
	c.setQueues([]QueuedItem{{Message: "steer"}}, []QueuedItem{{Message: "follow"}})
	if c.queueRevision == before || len(c.steeringItems()) != 1 || len(c.followUpItems()) != 1 || c.steeringItems()[0].Message != "steer" || c.followUpItems()[0].Message != "follow" {
		t.Fatalf("replacement: %+v", c)
	}
	before = c.queueRevision
	c.mutateQueue(LaneSteering, func(items []QueuedItem) { items[0].Message = "updated" })
	if c.queueRevision == before || c.steeringItems()[0].Message != "updated" {
		t.Fatalf("in-place update: %+v", c)
	}
}
