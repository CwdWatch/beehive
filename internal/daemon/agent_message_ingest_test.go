package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestAgentMessageWithdrawalWaitsForSessionLoop(t *testing.T) {
	for _, pause := range []bool{false, true} {
		name := "clear"
		if pause {
			name = "pause"
		}
		t.Run(name, func(t *testing.T) {
			worker := NewWorker(WorkerConfig{ActiveSessionID: "session", RecoveryJournalPath: filepath.Join(t.TempDir(), "journal")}, nil)
			setCreatedForTest(worker)
			sender := "child"
			worker.Core.setQueue(LaneSteering, []QueuedItem{{Message: "agent", AgentMessage: &sender}})
			worker.recoveryJournalReady = true
			if _, err := worker.recoveryJournalLocked(); err != nil {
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
			release := worker.holdSessionLoopForTest(t)
			defer release()
			done := make(chan DaemonResponse, 1)
			go func() {
				if pause {
					done <- worker.HandleAgentMessagesPause()
				} else {
					done <- worker.HandleAgentMessagesClear()
				}
			}()
			select {
			case <-done:
				t.Fatal("command completed while session loop was held")
			default:
			}
			release()
			select {
			case response := <-done:
				if !response.Success {
					t.Fatalf("response: %+v", response)
				}
			case <-ctx.Done():
				t.Fatal("command did not finish after session loop was released")
			}
			if loop.Snapshot().SteeringCount != 0 || worker.agentMessages.Paused() != pause {
				t.Fatal("agent messages were not withdrawn")
			}
		})
	}
}

type testInboxWithdraw struct{ messages []string }

func (i *testInboxWithdraw) WithdrawAgentMessages() []string   { return i.messages }
func (i *testInboxWithdraw) RefreshWakeRows(*SessionCore) bool { return false }
func TestClearQueuedAgentMessagesRetainsClientAndReportsInboxLane(t *testing.T) {
	key := "arrival"
	core := NewSessionCore("s")
	agent := "peer"
	core.setQueue(LaneSteering, []QueuedItem{{Message: "client"}, {Message: "agent", AgentMessage: &agent}})
	core.setQueue(LaneFollowUp, []QueuedItem{{Message: "wake", QueueKey: &key}})
	inbox := &testInboxWithdraw{messages: []string{"from inbox"}}
	cleared := ClearQueuedAgentMessages(core, inbox, "arrival")
	if len(core.steeringItems()) != 1 || core.steeringItems()[0].Message != "client" || len(cleared["followUp"]) != 1 || cleared["followUp"][0] != "from inbox" {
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
	setCreatedForTest(worker)
	sender := "peer"
	worker.Core.setQueue(LaneSteering, []QueuedItem{{Message: "agent", AgentMessage: &sender}, {Message: "client"}})

	paused := worker.DispatchCommand(context.Background(), "agent_messages_pause", json.RawMessage(`{}`))
	if !paused.Success || paused.Data.(map[string]any)["paused"] != true {
		t.Fatalf("pause response = %#v", paused)
	}
	if len(worker.Core.steeringItems()) != 1 || worker.Core.steeringItems()[0].Message != "client" {
		t.Fatalf("pause removed client prompt: %#v", worker.Core.steeringItems())
	}
	cleared := worker.DispatchCommand(context.Background(), "agent_messages_clear", json.RawMessage(`{}`))
	if !cleared.Success || cleared.Data.(map[string][]string)["steering"] == nil || len(cleared.Data.(map[string][]string)["steering"]) != 0 {
		t.Fatalf("clear response = %#v", cleared)
	}
	if len(worker.Core.steeringItems()) != 1 || worker.Core.steeringItems()[0].Message != "client" {
		t.Fatalf("clear removed client prompt: %#v", worker.Core.steeringItems())
	}
}

func TestAgentMessageClearReportsCheckpointFailure(t *testing.T) {
	for _, command := range []string{"agent_messages_pause", "agent_messages_clear"} {
		t.Run(command, func(t *testing.T) {
			dir := t.TempDir()
			worker := NewWorker(WorkerConfig{ActiveSessionID: "s", RecoveryJournalPath: filepath.Join(dir, "recovery")}, nil)
			setCreatedForTest(worker)
			journal, err := worker.recoveryJournalLocked()
			if err != nil {
				t.Fatal(err)
			}
			defer worker.closeRecoveryJournal()
			badHome := filepath.Join(dir, "not-a-directory")
			if err := os.WriteFile(badHome, nil, 0600); err != nil {
				t.Fatal(err)
			}
			journal.home = badHome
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
			setCreatedForTest(worker)
			sender := "peer"
			row := json.RawMessage(`{"role":"custom","customType":"agent_message","details":{"message":"peer"}}`)
			worker.Core.setQueue(LaneSteering, []QueuedItem{{Message: "peer", AgentMessage: &sender, CustomMessage: row}})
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
	session.setQueue(LaneFollowUp, []QueuedItem{{QueueKey: &arrivalKey, Preview: inboxStringPtr("old arrival"), Message: "old arrival", CustomMessage: inboxNoticeRow("old arrival", "arrival", 1)}})
	session.setQueue(LaneSteering, []QueuedItem{{QueueKey: &reminderKey, Message: "old reminder", CustomMessage: inboxNoticeRow("old reminder", "reminder", 1)}})

	workerAgentMessageInbox{engine: engine, inbox: inbox}.RefreshWakeRows(session)
	if got, want := *session.followUpItems()[0].Preview, "Inbox: 1 new message (agent-message)"; got != want {
		t.Fatalf("arrival preview = %q, want %q", got, want)
	}
	const detail = `urgent\u{1b}`
	if !strings.Contains(session.followUpItems()[0].Message, detail) || !strings.Contains(session.steeringItems()[0].Message, detail) {
		t.Fatalf("wake detail mismatch: arrival %q, reminder %q", session.followUpItems()[0].Message, session.steeringItems()[0].Message)
	}
}

func TestAgentMessagePauseWithdrawsDurableInboxMessages(t *testing.T) {
	engine := &AgentSessionEngine{}
	inbox := core.OpenSessionInbox(t.TempDir())
	sender := "peer"
	engine.SetInbox(inbox)
	engine.PushToLiveInbox(inbox, core.InboxNotice{Class: core.InboxClassAgentMessage, Sender: &sender, Text: "urgent"}, 1)
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s"}, engine)
	setCreatedForTest(worker)
	arrivalKey, reminderKey := inboxArrivalQueueKey, inboxReminderQueueKey
	worker.Core.setQueue(LaneFollowUp, []QueuedItem{{QueueKey: &arrivalKey, Message: "arrival"}})
	worker.Core.setQueue(LaneSteering, []QueuedItem{{QueueKey: &reminderKey, Message: "reminder"}})

	response := worker.DispatchCommand(context.Background(), "agent_messages_pause", json.RawMessage(`{}`))
	if !response.Success {
		t.Fatalf("pause response = %#v", response)
	}
	if count, _, _ := inbox.Count(); count != 0 {
		t.Fatalf("agent messages remain in inbox: %d", count)
	}
	if len(worker.Core.steeringItems()) != 0 || len(worker.Core.followUpItems()) != 0 {
		t.Fatalf("stale wake rows remain: steering=%#v followUp=%#v", worker.Core.steeringItems(), worker.Core.followUpItems())
	}
}
