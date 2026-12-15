package daemon

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestInboxAdmissionRejectsDeliveryAfterMessagingPaused(t *testing.T) {
	engine := &AgentSessionEngine{}
	inbox := core.NewMemorySessionInbox()
	engine.SetInbox(inbox)
	worker := NewWorker(WorkerConfig{}, engine)
	worker.agentMessages.SetPaused(true)
	_, err := worker.AdmitInboxNotice(inbox, engine, core.InboxNotice{Class: core.InboxClassAgentMessage, Text: "late"}, LaneSteering, nil)
	if err == nil {
		t.Fatal("paused agent message was admitted")
	}
	if count, _, _ := inbox.Count(); count != 0 {
		t.Fatalf("paused message persisted: %d", count)
	}
}

func TestHighPriorityInboxMessageInterruptsFollowUp(t *testing.T) {
	engine := &AgentSessionEngine{}
	inbox := core.NewMemorySessionInbox()
	engine.SetInbox(inbox)
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: t.TempDir() + "/recovery.jsonl"}, engine)
	worker.recoveryJournalReady = true
	defer worker.closeRecoveryJournal()
	worker.Core.Busy = true
	notice := core.InboxNotice{Class: core.InboxClassAgentMessage, Text: "urgent", Meta: map[string]any{"priority": "high"}}
	if _, err := worker.AdmitInboxNotice(inbox, engine, notice, LaneFollowUp, nil); err != nil {
		t.Fatal(err)
	}
	if len(worker.Core.steeringItems()) != 1 || len(worker.Core.followUpItems()) != 0 || !strings.Contains(worker.Core.steeringItems()[0].Message, "urgent") {
		t.Fatalf("high priority must interrupt: steering=%+v follow-up=%+v", worker.Core.steeringItems(), worker.Core.followUpItems())
	}
}

func TestFullInboxFollowUpKeepsDeliveryLane(t *testing.T) {
	engine := &AgentSessionEngine{}
	inbox := core.NewMemorySessionInbox()
	engine.SetInbox(inbox)
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: t.TempDir() + "/recovery.jsonl"}, engine)
	worker.recoveryJournalReady = true
	defer worker.closeRecoveryJournal()
	worker.Core.Busy = true
	for i := 1; i < core.DefaultAgentMessageMaxPendingPerSession; i++ {
		inbox.Push(core.InboxNotice{Class: core.InboxClassAgentMessage, Text: "held", Meta: map[string]any{"priority": "low"}}, uint64(i))
	}
	notice := core.InboxNotice{Class: core.InboxClassAgentMessage, Text: "follow up"}
	if _, err := worker.AdmitInboxNotice(inbox, engine, notice, LaneFollowUp, nil); err != nil {
		t.Fatal(err)
	}
	if len(worker.Core.steeringItems()) != 0 || len(worker.Core.followUpItems()) != 1 || !strings.Contains(worker.Core.followUpItems()[0].Message, "follow up") {
		t.Fatalf("full inbox ignored follow-up lane: steering=%+v follow-up=%+v", worker.Core.steeringItems(), worker.Core.followUpItems())
	}
}

func TestHeartbeatInboxRefusesFailedMailboxAppend(t *testing.T) {
	engine := &AgentSessionEngine{}
	inbox := core.NewMemorySessionInbox()
	engine.SetInbox(inbox)
	worker := NewWorker(WorkerConfig{}, engine)
	mailbox, err := openTestMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	worker.mailbox = mailbox
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	job := "job"
	notice := core.InboxNotice{Class: core.InboxClassHeartbeat, Sender: &job, Text: "heartbeat"}
	if _, err := worker.AdmitInboxNotice(inbox, engine, notice, LaneSteering, nil); err == nil {
		t.Fatal("heartbeat accepted despite mailbox failure")
	}
	if count, _, _ := inbox.Count(); count != 0 {
		t.Fatalf("failed heartbeat retained: %d", count)
	}
}

func TestAgentInboxRefusesFailedMailboxAppend(t *testing.T) {
	engine := &AgentSessionEngine{}
	inbox := core.NewMemorySessionInbox()
	engine.SetInbox(inbox)
	worker := NewWorker(WorkerConfig{}, engine)
	mailbox, err := openTestMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	worker.mailbox = mailbox
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	notice := core.InboxNotice{Class: core.InboxClassAgentMessage, Text: "must persist", Meta: map[string]any{"id": "failed"}}
	if _, err := worker.AdmitInboxNotice(inbox, engine, notice, LaneSteering, nil); err == nil {
		t.Fatal("agent message accepted despite mailbox failure")
	}
	if count, _, _ := inbox.Count(); count != 0 {
		t.Fatalf("failed message retained: %d", count)
	}
}

func TestAgentInboxDeliveryResumesStoppedSession(t *testing.T) {
	engine := &AgentSessionEngine{}
	inbox := core.NewMemorySessionInbox()
	engine.SetInbox(inbox)
	worker := NewWorker(WorkerConfig{}, engine)
	worker.Core.QueuedInputSuspended = true
	worker.Core.IgnoredBackgroundWakes = ignoredWakeLimit
	queued, err := worker.AdmitInboxNotice(inbox, engine, core.InboxNotice{Class: core.InboxClassAgentMessage, Text: "report"}, LaneSteering, nil)
	if err != nil || queued || worker.Core.QueuedInputSuspended || worker.Core.BackgroundWakesPaused() || len(worker.Core.steeringItems()) != 1 {
		t.Fatalf("queued=%v suspended=%v steering=%v err=%v", queued, worker.Core.QueuedInputSuspended, worker.Core.steeringItems(), err)
	}
}

func TestInboxReadDoesNotWithdrawUndeliveredAgentMessage(t *testing.T) {
	engine := &AgentSessionEngine{}
	inbox := core.NewMemorySessionInbox()
	engine.SetInbox(inbox)
	worker := NewWorker(WorkerConfig{}, engine)
	message := "request retained for model"
	_, err := worker.AdmitInboxNotice(inbox, engine, core.InboxNotice{Class: core.InboxClassAgentMessage, Text: message}, LaneSteering, nil)
	if err != nil {
		t.Fatal(err)
	}
	inbox.DrainMatching(core.InboxReadFilter{})
	workerAgentMessageInbox{engine: engine, inbox: inbox}.RefreshWakeRows(worker.Core)
	if len(worker.Core.steeringItems()) != 1 || !strings.Contains(worker.Core.steeringItems()[0].Message, message) {
		t.Fatalf("read removed pending message: %v", worker.Core.steeringItems())
	}
}

func TestAgentInboxArrivalContainsFullMessage(t *testing.T) {
	engine := &AgentSessionEngine{}
	inbox := core.NewMemorySessionInbox()
	engine.SetInbox(inbox)
	worker := NewWorker(WorkerConfig{}, engine)
	message := "parent request in full"
	_, err := worker.AdmitInboxNotice(inbox, engine, core.InboxNotice{Class: core.InboxClassAgentMessage, Text: message}, LaneSteering, nil)
	if err != nil || len(worker.Core.steeringItems()) != 1 || !strings.Contains(worker.Core.steeringItems()[0].Message, message) {
		t.Fatalf("arrival=%v err=%v", worker.Core.steeringItems(), err)
	}
}

func TestLowInboxArrivalJoinsNextWake(t *testing.T) {
	engine := &AgentSessionEngine{}
	inbox := core.NewMemorySessionInbox()
	engine.SetInbox(inbox)
	worker := NewWorker(WorkerConfig{}, engine)
	for _, priority := range []string{"low", "medium"} {
		notice := core.InboxNotice{Class: core.InboxClassAgentMessage, Text: priority, Meta: map[string]any{"priority": priority}}
		if _, err := worker.AdmitInboxNotice(inbox, engine, notice, LaneSteering, nil); err != nil {
			t.Fatal(err)
		}
	}
	batch, _ := engine.inboxArrivalBatch(inbox)
	if len(batch) != 2 || batch[0].Text != "low" || batch[1].Text != "medium" {
		t.Fatalf("arrival batch = %#v, want low followed by medium", batch)
	}
	if len(worker.Core.steeringItems()) != 1 {
		t.Fatalf("steering = %#v, want one coalesced wake", worker.Core.steeringItems())
	}
	preview, text := core.ArrivalNotice(batch, 2)
	text = core.AppendInboxPriorityDetails(text, batch)
	item := worker.Core.steeringItems()[0]
	if item.Message != text || item.Preview == nil || *item.Preview != preview {
		t.Fatalf("wake = %#v, want preview %q and message %q", item, preview, text)
	}
}

func TestReminderDoesNotFlushFullLowPriorityInbox(t *testing.T) {
	engine := &AgentSessionEngine{}
	inbox := core.NewMemorySessionInbox()
	engine.SetInbox(inbox)
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: t.TempDir() + "/recovery.jsonl"}, engine)
	worker.recoveryJournalReady = true
	t.Cleanup(func() { _ = worker.closeRecoveryJournal() })
	for i := 0; i < core.DefaultAgentMessageMaxPendingPerSession; i++ {
		inbox.Push(core.InboxNotice{Class: core.InboxClassAgentMessage, Text: "quiet", Meta: map[string]any{"priority": "low"}}, uint64(i))
	}
	worker.AdmitInboxReminder(inbox, engine)
	count, _, _ := inbox.Count()
	if count != core.DefaultAgentMessageMaxPendingPerSession || len(worker.Core.steeringItems()) != 0 {
		t.Fatalf("low priority inbox count=%d, steering=%#v; reminder must not deliver it", count, worker.Core.steeringItems())
	}
}

func TestAgentInboxIdentityAndPushRetirement(t *testing.T) {
	first := core.OpenSessionInbox(t.TempDir())
	second := core.OpenSessionInbox(t.TempDir())
	engine := &AgentSessionEngine{}
	engine.SetInbox(first)
	notice := core.InboxNotice{Class: core.InboxClassHeartbeat, Text: "ping"}
	if _, ok := engine.PushToLiveInbox(second, notice, 1); ok {
		t.Fatal("retired/unpublished inbox accepted push")
	}
	message, ok := engine.PushToLiveInbox(first, notice, 1)
	if !ok || message.Text != "ping" {
		t.Fatalf("live inbox push failed: %#v, %v", message, ok)
	}
	engine.ClearInbox()
	if engine.IsLiveInbox(first) {
		t.Fatal("cleared inbox remains live")
	}
	if _, ok := engine.PushToLiveInbox(first, notice, 2); ok {
		t.Fatal("cleared inbox accepted push")
	}
}

func TestConsumedBashCompletionRefusesFailedMailbox(t *testing.T) {
	engine := &AgentSessionEngine{}
	inbox := core.NewMemorySessionInbox()
	engine.SetInbox(inbox)
	worker := NewWorker(WorkerConfig{}, engine)
	mailbox, err := openTestMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	worker.mailbox = mailbox
	if _, err := worker.AdmitInboxNotice(inbox, engine, core.InboxNotice{Class: core.InboxClassBashDone, Text: "done", Meta: map[string]any{"pid": uint32(42), "command": "fixture"}}, LaneSteering, nil); err != nil {
		t.Fatal(err)
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	if err := worker.WithdrawBashCompletion(inbox, engine, core.BashConsumedNotice{PID: 42, Command: "fixture"}); err == nil {
		t.Fatal("mailbox failure was swallowed")
	}
	if count, _, _ := inbox.Count(); count != 1 {
		t.Fatal("notice removed despite failed withdrawal")
	}
}

func TestClearQueueWithdrawsInboxBatch(t *testing.T) {
	for _, row := range []string{"arrival", "reminder"} {
		t.Run(row, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "mailbox")
			mailbox, err := openTestMailbox(path)
			if err != nil {
				t.Fatal(err)
			}
			engine := &AgentSessionEngine{}
			inbox := core.NewMemorySessionInbox()
			engine.SetInbox(inbox)
			worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
			setCreatedForTest(worker)
			worker.mailbox = mailbox
			// A silent advisory piggybacks on the batch but is not itself queued.
			notice := core.InboxNotice{Class: core.InboxClassAgentMessage, Text: "keep", Meta: map[string]any{"id": "request", "priority": "low"}}
			if _, err := worker.AdmitInboxNoticeWithoutWake(inbox, engine, notice, LaneSteering, nil); err != nil {
				t.Fatal(err)
			}
			for _, class := range []string{core.InboxClassBashDone, core.InboxClassChildExited} {
				if _, err := worker.AdmitInboxNotice(inbox, engine, core.InboxNotice{Class: class, Text: "done"}, LaneFollowUp, nil); err != nil {
					t.Fatal(err)
				}
			}
			batch := worker.Core.followUpItems()
			if len(batch) != 1 || len(batch[0].InputIDs) != 3 {
				t.Fatalf("expected one coalesced batch, got %+v", batch)
			}
			if row == "reminder" {
				if err := mailbox.ConsumeMany(batch[0].InputIDs); err != nil {
					t.Fatal(err)
				}
				worker.Core.setQueues(nil, nil)
				worker.AdmitInboxReminder(inbox, engine)
			}
			if response := worker.HandleClearQueue(); !response.Success {
				t.Fatalf("clear failed: %+v", response)
			}
			if waiting := inbox.WaitingMessages(); len(waiting) != 1 || waiting[0].MailboxID != "request" {
				t.Errorf("live inbox after clear: %+v", waiting)
			}
			if err := mailbox.Close(); err != nil {
				t.Fatal(err)
			}
			mailbox, err = openTestMailbox(path)
			if err != nil {
				t.Fatal(err)
			}
			defer mailbox.Close()
			if pending := mailbox.Pending(); len(pending) != 1 || pending[0].ID != "request" {
				t.Fatalf("pending after reopen: %d, want only request", len(pending))
			}
		})
	}
}

func TestConsumedBashCompletionWithdrawsMailboxInput(t *testing.T) {
	engine := &AgentSessionEngine{}
	inbox := core.NewMemorySessionInbox()
	engine.SetInbox(inbox)
	worker := NewWorker(WorkerConfig{}, engine)
	mailbox, err := openTestMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	worker.mailbox = mailbox
	if _, err := worker.AdmitInboxNotice(inbox, engine, core.InboxNotice{Class: core.InboxClassBashDone, Text: "done", Meta: map[string]any{"pid": uint32(42), "command": "fixture"}}, LaneSteering, nil); err != nil {
		t.Fatal(err)
	}
	id := inbox.WaitingMessages()[0].MailboxID
	worker.WithdrawBashCompletion(inbox, engine, core.BashConsumedNotice{PID: 42, Command: "fixture"})
	if !mailbox.Withdrawn(id) {
		t.Fatal("consumed bash notice was not withdrawn from mailbox")
	}
}

func TestRetiredInboxCannotWithdrawReplacementBashCompletion(t *testing.T) {
	engine := &AgentSessionEngine{}
	retired, replacement := core.NewMemorySessionInbox(), core.NewMemorySessionInbox()
	engine.SetInbox(retired)
	engine.SetInbox(replacement)
	worker := NewWorker(WorkerConfig{}, engine)
	row, err := json.Marshal(map[string]any{"customType": core.ASYNC_BASH_COMPLETION_CUSTOM_TYPE, "details": map[string]any{"pid": 42, "command": "fixture"}})
	if err != nil {
		t.Fatal(err)
	}
	worker.Core.Enqueue(LaneFollowUp, QueuedItem{CustomMessage: row})
	notice := core.BashConsumedNotice{PID: 42, Command: "fixture"}
	worker.WithdrawBashCompletion(retired, engine, notice)
	if len(worker.Core.followUpItems()) != 1 {
		t.Fatal("retired inbox removed the replacement's completion")
	}
	worker.WithdrawBashCompletion(replacement, engine, notice)
	if len(worker.Core.followUpItems()) != 0 {
		t.Fatal("live inbox did not remove its completion")
	}
}

func TestWorkerInboxReadReconcilesQueuedNotices(t *testing.T) {
	engine := &AgentSessionEngine{config: AgentEngineConfig{AgentDir: t.TempDir()}, goalContinuation: &GoalContinuationGate{}, autonomousContinuation: &AutonomousContinuationGate{}}
	inbox := core.NewMemorySessionInbox()
	engine.SetInbox(inbox)
	worker := NewWorker(WorkerConfig{}, engine)
	worker.Core.IgnoredBackgroundWakes = 3
	if err := worker.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(worker.Stop)
	inbox.SetReadHook(engine.InboxReadHook())
	inbox.Push(core.InboxNotice{Class: core.InboxClassHeartbeat, Text: "ping"}, 1)
	var handlers core.HostRequestHandlers
	core.RegisterInboxHostHandlers(inbox, &handlers)
	read, ok := handlers.Get(core.InboxReadRequestType)
	if !ok {
		t.Fatal("missing inbox read handler")
	}
	if _, err := read(core.HostRequestPayload{}); err != nil {
		t.Fatal(err)
	}
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		if !core.InboxReadSincePickup || core.IgnoredBackgroundWakes != 0 {
			t.Errorf("inbox read not reconciled: read=%t, ignored wakes=%d", core.InboxReadSincePickup, core.IgnoredBackgroundWakes)
		}
	})
}

func TestSessionInboxDrainRunsHookAfterUnlock(t *testing.T) {
	inbox := core.NewMemorySessionInbox()
	called := false
	inbox.SetReadHook(func(got *core.SessionInbox, _ string, _ []core.InboxMessage) {
		called = true
		if count, _, _ := got.Count(); count != 0 {
			t.Error("hook observed drained messages")
		}
	})
	inbox.Push(core.InboxNotice{Class: core.InboxClassHeartbeat, Text: "ping"}, 1)
	var handlers core.HostRequestHandlers
	core.RegisterInboxHostHandlers(inbox, &handlers)
	read, ok := handlers.Get(core.InboxReadRequestType)
	if !ok {
		t.Fatal("inbox read handler not registered")
	}
	if _, err := read(core.HostRequestPayload{}); err != nil || !called {
		t.Fatalf("read err=%v hook-called=%v", err, called)
	}
}

func TestInboxReadPublishesReconciledQueue(t *testing.T) {
	engine := &AgentSessionEngine{config: AgentEngineConfig{AgentDir: t.TempDir()}, goalContinuation: &GoalContinuationGate{}, autonomousContinuation: &AutonomousContinuationGate{}}
	inbox := core.NewMemorySessionInbox()
	engine.SetInbox(inbox)
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
	worker.Core.Busy = true
	worker.Core.QueuedInputSuspended = true
	if err := worker.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(worker.Stop)
	inbox.SetReadHook(engine.InboxReadHook())
	engine.PushToLiveInbox(inbox, core.InboxNotice{Class: core.InboxClassHeartbeat, Text: "first"}, 1)
	engine.PushToLiveInbox(inbox, core.InboxNotice{Class: core.InboxClassBashDone, Text: "second"}, 2)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.setQueue(LaneSteering, []QueuedItem{{Message: "old", Preview: inboxStringPtr("old"), QueueKey: inboxStringPtr(InboxArrivalQueueKey), CustomMessage: inboxNoticeRow("old", "arrival", 1)}})
		core.setQueue(LaneFollowUp, []QueuedItem{{Message: "old", QueueKey: inboxStringPtr(InboxReminderQueueKey), CustomMessage: inboxNoticeRow("old", "reminder", 1)}})
	})
	events := worker.Events.Subscribe()
	var handlers core.HostRequestHandlers
	core.RegisterInboxHostHandlers(inbox, &handlers)
	read, ok := handlers.Get(core.InboxReadRequestType)
	if !ok {
		t.Fatal("missing inbox read handler")
	}
	for _, step := range []struct {
		filter string
		count  uint32
	}{{`{"class":"heartbeat"}`, 2}, {`{}`, 0}} {
		if _, err := read(core.HostRequestPayload{Data: json.RawMessage(step.filter)}); err != nil {
			t.Fatal(err)
		}
		select {
		case frame := <-events:
			var envelope struct {
				Event struct {
					Type    string                `json:"type"`
					Actions SessionActionSnapshot `json:"actions"`
				} `json:"event"`
			}
			if err := json.Unmarshal(frame.Payload, &envelope); err != nil {
				t.Fatal(err)
			}
			if envelope.Event.Type != "session_action_update" || envelope.Event.Actions.QueuedCount != step.count {
				t.Fatalf("event = %s", frame.Payload)
			}
		case <-time.After(time.Second):
			t.Fatal("read did not publish action update")
		}
		worker.mutateCoreForTest(t, func(core *SessionCore) {
			for _, lane := range [][]QueuedItem{core.steeringItems(), core.followUpItems()} {
				for _, item := range lane {
					var row struct {
						Content string `json:"content"`
					}
					if err := json.Unmarshal(item.CustomMessage, &row); err != nil || row.Content != item.Message || item.Message == "old" {
						t.Errorf("row not refreshed: %#v %s", item, item.CustomMessage)
					}
				}
			}
		})
	}
}

// A session that ended its turn to wait for a bash completion, after earlier wakes it ignored,
// never woke when the completion arrived: the pause held every background wake forever.
func TestNewBashCompletionWakesPausedSession(t *testing.T) {
	engine := &AgentSessionEngine{}
	inbox := core.NewMemorySessionInbox()
	engine.SetInbox(inbox)
	worker := NewWorker(WorkerConfig{}, engine)
	worker.Core.IgnoredBackgroundWakes = ignoredWakeLimit
	if _, err := worker.AdmitInboxNotice(inbox, engine, core.InboxNotice{Class: core.InboxClassBashDone, Text: "[bash-done pid:1 exit:0]"}, LaneFollowUp, nil); err != nil {
		t.Fatal(err)
	}
	if worker.Core.BackgroundWakesPaused() || worker.Core.HoldsBackgroundWakes() {
		t.Fatalf("new bash completion stayed held: ignored=%d queue=%v", worker.Core.IgnoredBackgroundWakes, worker.Core.followUpItems())
	}
}
