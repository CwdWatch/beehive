package core

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestCreateAgentObserveMessagePreviewUsesStructMessages(t *testing.T) {
	var user agent.AgentMessage
	if err := json.Unmarshal([]byte(`{"role":"user","timestamp":12,"content":{"blocks":[{"type":"text","text":"hello"}]}}`), &user); err != nil {
		t.Fatal(err)
	}
	got := CreateAgentObserveMessagePreview(user, 3, 20)
	if got.Role != "user" || got.Text != "hello" || got.Timestamp == nil || *got.Timestamp != 12 {
		t.Fatalf("user preview = %#v", got)
	}

	var assistant agent.AgentMessage
	if err := json.Unmarshal([]byte(`{"role":"assistant","timestamp":15,"content":[{"type":"text","text":"visible"},{"type":"toolCall","id":"call","name":"private_tool","arguments":{"secret":"no"}}]}`), &assistant); err != nil {
		t.Fatal(err)
	}
	got = CreateAgentObserveMessagePreview(assistant, 4, 4)
	if got.Role != "assistant" || got.Text != "visi" || !got.Truncated || !reflect.DeepEqual(got.ToolCalls, []string{"private_tool"}) {
		t.Fatalf("assistant preview = %#v", got)
	}
	encoded, err := json.Marshal(assistant)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Content []map[string]json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	var text, toolName string
	if err := json.Unmarshal(wire.Content[0]["text"], &text); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(wire.Content[1]["name"], &toolName); err != nil {
		t.Fatal(err)
	}
	if text != "visible" || toolName != "private_tool" {
		t.Fatalf("assistant content did not use Rust tagged-enum wire shape: %s", encoded)
	}
	if _, nested := wire.Content[1]["toolCall"]; nested {
		t.Fatalf("tool call was nested instead of tagged: %s", encoded)
	}
}

func TestObserveValuesHideSessionFileAndIncludeNullRelationship(t *testing.T) {
	file := "/private/session.jsonl"
	summary := AgentObserveSummary{SessionFile: &file}
	got := summary.Value()
	want := map[string]any{
		"activeSessionId": (*string)(nil), "sessionId": "", "sessionName": (*string)(nil),
		"relationship": nil, "runtimeKind": (*string)(nil), "status": "running",
		"isCurrent": false, "isStreaming": false, "isCompacting": false,
		"attachedClients": uint64(0), "queuedCount": uint64(0), "isSessionActive": false,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("summary = %#v, want %#v", got, want)
	}
	health := AgentContextHealth{}.Value()
	if relationship, ok := health["relationship"]; !ok || relationship != nil {
		t.Fatalf("health relationship = %#v, present = %v", relationship, ok)
	}
}
