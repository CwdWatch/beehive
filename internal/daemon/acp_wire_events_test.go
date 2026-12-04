package daemon

import "testing"

func TestAcpWireUpdatesCorrelateMessagesAndTools(t *testing.T) {
	s := AcpWireMappingState{}
	AcpWireUpdates(map[string]any{"type": "message_start", "message": map[string]any{"role": "assistant"}}, &s)
	updates := AcpWireUpdates(map[string]any{"type": "message_update", "message": map[string]any{"role": "assistant"}, "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": "hi"}}, &s)
	if len(updates) != 1 || updates[0]["messageId"] != "beehive-assistant-1" {
		t.Fatalf("%v", updates)
	}
	tool := AcpWireUpdates(map[string]any{"type": "tool_execution_start", "toolCallId": "c", "toolName": "bash", "args": map[string]any{"command": "ls"}}, &s)
	if tool[0]["kind"] != AcpToolExecute {
		t.Fatalf("%v", tool)
	}
}
func TestAcpToolResultText(t *testing.T) {
	if got := AcpToolResultText(map[string]any{"content": []any{map[string]any{"type": "text", "text": "ok"}}}); got != "ok" {
		t.Fatal(got)
	}
}
