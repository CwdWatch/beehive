package daemon

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestTurnEndWirePayload(t *testing.T) {
	message := agent.AgentMessage{Assistant: &agent.AssistantMessage{Model: "m", StopReason: agent.StopReasonStop}}
	result := agent.ToolResultMessage{ToolCallID: "call", ToolName: "bash", Content: []agent.ToolResultContent{agent.ToolResultText("done")}}
	for _, results := range [][]agent.ToolResultMessage{nil, {result}} {
		event, ok, err := agentEventValue(agent.AgentEvent{Kind: "turnEnd", Message: &message, ToolResults: results})
		if err != nil || !ok || event.Type != "turn_end" {
			t.Fatalf("event=%+v ok=%v err=%v", event, ok, err)
		}
		var got map[string]any
		if err := json.Unmarshal(event.Payload, &got); err != nil {
			t.Fatal(err)
		}
		msg, err := sessionWireValue(message)
		if err != nil {
			t.Fatal(err)
		}
		tools := make([]any, 0, len(results))
		for _, result := range results {
			value, err := sessionWireValue(agent.AgentMessage{ToolResult: &result})
			if err != nil {
				t.Fatal(err)
			}
			tools = append(tools, value)
		}
		want := map[string]any{"message": msg, "toolResults": tools}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("payload=%#v, want %#v", got, want)
		}
	}
}
