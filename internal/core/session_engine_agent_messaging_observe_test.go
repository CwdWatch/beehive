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
	if err := json.Unmarshal([]byte(`{"role":"assistant","timestamp":15,"content":[{"type":"text","text":"visible"},{"type":"toolCall","name":"private_tool","arguments":{"secret":"no"}}]}`), &assistant); err != nil {
		t.Fatal(err)
	}
	got = CreateAgentObserveMessagePreview(assistant, 4, 4)
	if got.Role != "assistant" || got.Text != "visi" || !got.Truncated || !reflect.DeepEqual(got.ToolCalls, []string{"private_tool"}) {
		t.Fatalf("assistant preview = %#v", got)
	}
}
