package core

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

func TestResolveLoopTailReleaseWithExistingExchanges(t *testing.T) {
	assistant := func(ts int64, id string) agent.AgentMessage {
		return agent.AgentMessage{Assistant: &agent.AssistantMessage{Timestamp: ts, Content: []agent.AssistantContent{{ToolCall: &agent.ToolCall{ID: id}}}}}
	}
	prefix := []agent.AgentMessage{
		assistant(10, "prior"),
		{ToolResult: &agent.ToolResultMessage{ToolCallID: "prior", Timestamp: 11}},
		assistant(12, "release"),
	}
	result := agent.ToolResultMessage{ToolCallID: "release", ToolName: types.PythonToolName, Details: json.RawMessage(`{"releaseToolOutputs":{"tail":1,"exchanges":[["stale",1,2]]},"other":"preserved"}`)}
	ResolveLoopTailRelease(&result, prefix)
	raw, err := json.Marshal(result.Details)
	if err != nil {
		t.Fatal(err)
	}
	var got any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	var want any
	if err := json.Unmarshal([]byte(`{"releaseToolOutputs":{"exchanges":[["prior",10,11]]},"other":"preserved"}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resolved details = %s, want %v", raw, want)
	}
}

func TestTailReceiptPreservesOrderedDetailsOnLanding(t *testing.T) {
	assistant := func(ts int64, id string) agent.AgentMessage {
		return agent.AgentMessage{Assistant: &agent.AssistantMessage{Timestamp: ts, Content: []agent.AssistantContent{{ToolCall: &agent.ToolCall{ID: id}}}}}
	}
	prefix := []agent.AgentMessage{assistant(10, "prior"), {ToolResult: &agent.ToolResultMessage{ToolCallID: "prior", Timestamp: 11}}, assistant(12, "release")}
	result := agent.ToolResultMessage{ToolCallID: "release", ToolName: types.PythonToolName, Details: json.RawMessage(`{"z":1,"releaseToolOutputs":{"tail":1,"note":"drop"},"a":{"z":2,"a":3}}`)}
	accounting := NewToolOutputAccounting()
	accounting.Landing(&result, prefix, nil, agent.Model{})
	raw, err := json.Marshal(result.Details)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"z":1,"releaseToolOutputs":{"exchanges":[["prior",10,11]]},"a":{"z":2,"a":3}}`
	if string(raw) != want {
		t.Fatalf("resolved details = %s, want %s", raw, want)
	}
}
