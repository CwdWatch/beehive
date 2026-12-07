package core

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestAgentEndEventEmptyMessages(t *testing.T) {
	got, err := json.Marshal(AgentEventJSON(agent.AgentEvent{Kind: "agentEnd"}))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"messages":[],"type":"agent_end"}` {
		t.Fatalf("event = %s", got)
	}
}

func TestToolCallEndEventPreservesIntegerArguments(t *testing.T) {
	event := agent.AgentEvent{Kind: "messageUpdate", AssistantEvent: &agent.AssistantMessageEvent{
		Kind: "toolCallEnd", ToolCall: &agent.ToolCall{ID: "call-1", Name: "tool", Arguments: json.RawMessage(`{"count":9007199254740993}`)},
	}}
	got, err := json.Marshal(AgentEventJSON(event))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"assistantMessageEvent":{"contentIndex":0,"toolCall":{"arguments":{"count":9007199254740993},"id":"call-1","name":"tool","type":"toolCall"},"type":"toolcall_end"},"message":null,"type":"message_update"}`
	if string(got) != want {
		t.Fatalf("event = %s, want %s", got, want)
	}
}
