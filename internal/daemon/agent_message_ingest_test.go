package daemon

import "testing"

type testInboxWithdraw struct{ messages []string }

func (i *testInboxWithdraw) WithdrawAgentMessages() []string    { return i.messages }
func (i *testInboxWithdraw) RefreshWakeRows(*AgentMessageQueue) {}
func TestClearQueuedAgentMessagesRetainsClientAndReportsInboxLane(t *testing.T) {
	key := "arrival"
	queue := &AgentMessageQueue{Steering: []AgentMessageQueueItem{{Message: "client"}, {Message: "agent", AgentMessage: true}}, FollowUp: []AgentMessageQueueItem{{Message: "wake", QueueKey: &key}}}
	inbox := &testInboxWithdraw{messages: []string{"from inbox"}}
	cleared := ClearQueuedAgentMessages(queue, inbox, "arrival")
	if len(queue.Steering) != 1 || queue.Steering[0].Message != "client" || len(cleared["followUp"]) != 1 || cleared["followUp"][0] != "from inbox" {
		t.Fatalf("unexpected clear: %#v, %#v", queue, cleared)
	}
}
func TestAgentMessagePauseGate(t *testing.T) {
	state := NewAgentMessageIngest()
	if err := state.RefuseDelivery(); err != nil {
		t.Fatal(err)
	}
	state.Pause(&AgentMessageQueue{}, nil, "")
	if err := state.RefuseDelivery(); err == nil || err.Error() != "Agent messaging is paused" {
		t.Fatalf("wrong pause error: %v", err)
	}
	state.Resume()
	if err := state.RefuseDelivery(); err != nil {
		t.Fatal(err)
	}
}
