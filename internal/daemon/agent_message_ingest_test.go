package daemon

import "testing"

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
