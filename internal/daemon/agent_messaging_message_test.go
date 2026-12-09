package daemon

import "testing"

func TestReceiptFromWirePreservesOptionalRoleAndResolvedTarget(t *testing.T) {
	role := "child"
	input := AgentMessageInput{Target: "alias", Message: "hello", ReceiverRole: &role}
	receipt, ok := ReceiptFromWire(map[string]any{"id": "m1", "target": map[string]any{"activeSessionId": "active", "sessionId": "durable", "sessionName": "worker", "runtimeKind": "subagent"}, "deliveryStatus": "delivered", "deliveryMode": "follow_up", "deliveredAt": "now"}, input)
	if !ok || receipt.Target != "active" || receipt.ReceiverRole != role || receipt.DeliveryMode != "follow_up" || receipt.DeliveryStatus != "delivered" || receipt.Message != "hello" {
		t.Fatalf("unexpected receipt: %#v, %v", receipt, ok)
	}
}
func TestReceiptFromWireFallsBackToSelectorAndQueuedSteer(t *testing.T) {
	receipt, ok := ReceiptFromWire(map[string]any{"id": "m2", "target": map[string]any{}}, AgentMessageInput{Target: "durable", Message: "hello"})
	if !ok || receipt.Target != "durable" || receipt.DeliveryStatus != "queued" || receipt.DeliveryMode != "steer" || receipt.ReceiverRole != "" {
		t.Fatalf("unexpected receipt: %#v, %v", receipt, ok)
	}
}

func TestReceiptFromWireRejectsInvalidDeliveryStatus(t *testing.T) {
	input := AgentMessageInput{Target: "child", Message: "hello"}
	data := map[string]any{"id": "m", "target": map[string]any{}, "deliveryStatus": "failed"}
	if receipt, ok := ReceiptFromWire(data, input); ok {
		t.Fatalf("invalid status became a successful receipt: %#v", receipt)
	}
}
