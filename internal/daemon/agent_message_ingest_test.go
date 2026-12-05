package daemon

import (
	"context"
	"encoding/json"
	"testing"
)

type testInboxWithdraw struct{ messages []string }

func (i *testInboxWithdraw) WithdrawAgentMessages() []string { return i.messages }
func (i *testInboxWithdraw) RefreshWakeRows(*SessionCore)    {}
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
