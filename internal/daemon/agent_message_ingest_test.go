package daemon

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

type testInboxWithdraw struct{ messages []string }

func (i *testInboxWithdraw) WithdrawAgentMessages() []string   { return i.messages }
func (i *testInboxWithdraw) RefreshWakeRows(*SessionCore) bool { return false }
func TestClearQueuedAgentMessagesRetainsClientAndReportsInboxLane(t *testing.T) {
	key := "arrival"
	core := NewSessionCore("s")
	agent := "peer"
	core.Steering = []QueuedItem{{Message: "client"}, {Message: "agent", AgentMessage: &agent}}
	core.FollowUp = []QueuedItem{{Message: "wake", QueueKey: &key}}
	inbox := &testInboxWithdraw{messages: []string{"from inbox"}}
	cleared := ClearQueuedAgentMessages(core, inbox, "arrival")
	if len(core.Steering) != 1 || core.Steering[0].Message != "client" || len(cleared["followUp"]) != 1 || cleared["followUp"][0] != "from inbox" {
		t.Fatalf("unexpected clear: %#v, %#v", core, cleared)
	}
}
func TestAgentMessagePauseGate(t *testing.T) {
	state := NewAgentMessageIngest()
	if err := state.RefuseDelivery(); err != nil {
		t.Fatal(err)
	}
	state.Pause(NewSessionCore("s"), nil, "")
	if err := state.RefuseDelivery(); err == nil || err.Error() != "Agent messaging is paused" {
		t.Fatalf("wrong pause error: %v", err)
	}
	state.Resume()
	if err := state.RefuseDelivery(); err != nil {
		t.Fatal(err)
	}
}

func TestAgentMessageCommandsDispatchAndClearOnlyAgentItems(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s"}, nil)
	worker.Core.Created = true
	sender := "peer"
	worker.Core.Steering = []QueuedItem{{Message: "agent", AgentMessage: &sender}, {Message: "client"}}

	paused := worker.DispatchCommand(context.Background(), "agent_messages_pause", json.RawMessage(`{}`))
	if !paused.Success || paused.Data.(map[string]any)["paused"] != true {
		t.Fatalf("pause response = %#v", paused)
	}
	if len(worker.Core.Steering) != 1 || worker.Core.Steering[0].Message != "client" {
		t.Fatalf("pause removed client prompt: %#v", worker.Core.Steering)
	}
	cleared := worker.DispatchCommand(context.Background(), "agent_messages_clear", json.RawMessage(`{}`))
	if !cleared.Success || cleared.Data.(map[string][]string)["steering"] == nil || len(cleared.Data.(map[string][]string)["steering"]) != 0 {
		t.Fatalf("clear response = %#v", cleared)
	}
	if len(worker.Core.Steering) != 1 || worker.Core.Steering[0].Message != "client" {
		t.Fatalf("clear removed client prompt: %#v", worker.Core.Steering)
	}
}

func TestAgentMessageClearReportsCheckpointFailure(t *testing.T) {
	for _, command := range []string{"agent_messages_pause", "agent_messages_clear"} {
		t.Run(command, func(t *testing.T) {
			dir := t.TempDir()
			worker := NewWorker(WorkerConfig{ActiveSessionID: "s", RecoveryJournalPath: filepath.Join(dir, "recovery")}, nil)
			worker.Core.Created = true
			journal, err := worker.recoveryJournalLocked()
			if err != nil {
				t.Fatal(err)
			}
			defer worker.closeRecoveryJournal()
			journal.path = dir
			if response := worker.DispatchCommand(context.Background(), command, json.RawMessage(`{}`)); response.Success {
				t.Fatal("clear falsely reported durable success")
			}
		})
	}
}

func TestAgentMessageClearPersistsQueueRemoval(t *testing.T) {
	for _, command := range []string{"agent_messages_pause", "agent_messages_clear"} {
		t.Run(command, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "recovery.jsonl")
			worker := NewWorker(WorkerConfig{ActiveSessionID: "s", RecoveryJournalPath: path}, nil)
			worker.Core.Created = true
			sender := "peer"
			row := json.RawMessage(`{"role":"custom","customType":"agent_message","details":{"message":"peer"}}`)
			worker.Core.Steering = []QueuedItem{{Message: "peer", AgentMessage: &sender, CustomMessage: row}}
			journal, err := worker.recoveryJournalLocked()
			if err != nil {
				t.Fatal(err)
			}
			defer worker.closeRecoveryJournal()
			worker.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: "steer_queued"})
			if response := worker.DispatchCommand(context.Background(), command, json.RawMessage(`{}`)); !response.Success {
				t.Fatalf("clear: %+v", response)
			}
			steering, _, _, err := restoreQueueSnapshot(journal, "s")
			if err != nil {
				t.Fatal(err)
			}
			if len(steering) != 0 {
				t.Fatalf("cleared message restored: %+v", steering)
			}
		})
	}
}

func TestAgentMessageInboxRefreshesExistingWakeRows(t *testing.T) {
	engine := &AgentSessionEngine{}
	inbox := core.OpenSessionInbox(t.TempDir())
	engine.SetInbox(inbox)
	sender := "peer"
	engine.PushToLiveInbox(inbox, core.InboxNotice{Class: core.InboxClassAgentMessage, Sender: &sender, Text: "urgent\x1b", Meta: map[string]any{"priority": "high"}}, 1)
	session := NewSessionCore("s")
	arrivalKey, reminderKey := inboxArrivalQueueKey, inboxReminderQueueKey
	session.FollowUp = []QueuedItem{{QueueKey: &arrivalKey, Preview: inboxStringPtr("old arrival"), Message: "old arrival", CustomMessage: inboxNoticeRow("old arrival", "arrival", 1)}}
	session.Steering = []QueuedItem{{QueueKey: &reminderKey, Message: "old reminder", CustomMessage: inboxNoticeRow("old reminder", "reminder", 1)}}

	workerAgentMessageInbox{engine: engine, inbox: inbox}.RefreshWakeRows(session)
	if got, want := *session.FollowUp[0].Preview, "Inbox: 1 new message (agent-message)"; got != want {
		t.Fatalf("arrival preview = %q, want %q", got, want)
	}
	const detail = `urgent\u{1b}`
	if !strings.Contains(session.FollowUp[0].Message, detail) || !strings.Contains(session.Steering[0].Message, detail) {
		t.Fatalf("wake detail mismatch: arrival %q, reminder %q", session.FollowUp[0].Message, session.Steering[0].Message)
	}
}

func TestAgentMessagePauseWithdrawsDurableInboxMessages(t *testing.T) {
	engine := &AgentSessionEngine{}
	inbox := core.OpenSessionInbox(t.TempDir())
	sender := "peer"
	engine.SetInbox(inbox)
	engine.PushToLiveInbox(inbox, core.InboxNotice{Class: core.InboxClassAgentMessage, Sender: &sender, Text: "urgent"}, 1)
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s"}, engine)
	worker.Core.Created = true
	arrivalKey, reminderKey := inboxArrivalQueueKey, inboxReminderQueueKey
	worker.Core.FollowUp = []QueuedItem{{QueueKey: &arrivalKey, Message: "arrival"}}
	worker.Core.Steering = []QueuedItem{{QueueKey: &reminderKey, Message: "reminder"}}

	response := worker.DispatchCommand(context.Background(), "agent_messages_pause", json.RawMessage(`{}`))
	if !response.Success {
		t.Fatalf("pause response = %#v", response)
	}
	if count, _, _ := inbox.Count(); count != 0 {
		t.Fatalf("agent messages remain in inbox: %d", count)
	}
	if len(worker.Core.Steering) != 0 || len(worker.Core.FollowUp) != 0 {
		t.Fatalf("stale wake rows remain: steering=%#v followUp=%#v", worker.Core.Steering, worker.Core.FollowUp)
	}
}
