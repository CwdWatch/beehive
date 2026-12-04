package daemon

import (
	"encoding/json"
	"testing"
)

func TestReceivingTargetDefaultsAndOptionalName(t *testing.T) {
	target := receivingTarget(ReceivingSessionSummary{SessionID: "session"})
	var got map[string]any
	if err := json.Unmarshal(target, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"activeSessionId": "", "sessionId": "session", "runtimeKind": "top-level"}
	if len(got) != len(want) {
		t.Fatalf("target = %s", target)
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s = %v, want %v", key, got[key], value)
		}
	}
}

func TestAgentMessageReceiptStatusAndSender(t *testing.T) {
	target := json.RawMessage(`{"sessionId":"target"}`)
	sender := json.RawMessage(`{"sessionId":"sender"}`)
	receipt := agentMessageReceipt("id", target, "hello", LaneFollowUp, true, sender)
	var got map[string]any
	if err := json.Unmarshal(receipt, &got); err != nil {
		t.Fatal(err)
	}
	if got["deliveryStatus"] != "queued" || got["deliveryMode"] != "follow_up" || got["id"] != "id" {
		t.Fatalf("receipt = %s", receipt)
	}
	if _, ok := got["queuedAt"]; !ok {
		t.Fatalf("missing queuedAt: %s", receipt)
	}
	if _, ok := got["from"]; !ok {
		t.Fatalf("missing from: %s", receipt)
	}
}

func TestPendingAgentMessages(t *testing.T) {
	message := "hello"
	count := pendingAgentMessages(2, []QueuedItem{{AgentMessage: &message}, {}}, []QueuedItem{{AgentMessage: &message}})
	if count != 4 {
		t.Fatalf("count = %d, want 4", count)
	}
}
