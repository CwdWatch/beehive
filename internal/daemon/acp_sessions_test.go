package daemon

import "testing"

func TestAcpSessionInfoFiltersEmptyAndSubagentRows(t *testing.T) {
	if AcpSessionInfo(map[string]any{"rlmDepth": 1, "messageCount": 2}) != nil {
		t.Fatal("subagent listed")
	}
	if AcpSessionInfo(map[string]any{"messageCount": 0}) != nil {
		t.Fatal("empty listed")
	}
	row := AcpSessionInfo(map[string]any{"id": "s", "cwd": "/tmp", "firstMessage": "hello", "messageCount": 2})
	if row["title"] != "hello" {
		t.Fatalf("%v", row)
	}
}
func TestAcpHistoryReplayOrder(t *testing.T) {
	messages := []map[string]any{{"role": "user", "content": []any{map[string]any{"type": "text", "text": "x"}}}, {"role": "assistant", "content": []any{map[string]any{"type": "thinking", "thinking": "t"}, map[string]any{"type": "text", "text": "a"}, map[string]any{"type": "toolCall", "id": "c", "name": "bash", "arguments": map[string]any{}}}}, {"role": "toolResult", "toolCallId": "c"}}
	got := AcpHistoryUpdates(messages)
	if len(got) != 5 || got[0]["sessionUpdate"] != "user_message_chunk" || got[1]["sessionUpdate"] != "agent_thought_chunk" || got[2]["sessionUpdate"] != "agent_message_chunk" || got[3]["sessionUpdate"] != "tool_call" || got[4]["sessionUpdate"] != "tool_call_update" {
		t.Fatalf("%v", got)
	}
}
