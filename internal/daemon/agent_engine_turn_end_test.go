package daemon

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestAssistantDeltaReachesACP(t *testing.T) {
	message := agent.AgentMessage{Assistant: &agent.AssistantMessage{Model: "fixture"}}
	event, ok, err := agentEventValue(agent.AgentEvent{Kind: "messageUpdate", Message: &message,
		AssistantEvent: &agent.AssistantMessageEvent{Kind: "textDelta", Delta: "fixture reply"}})
	if err != nil || !ok || event.Type != "assistant_update" {
		t.Fatalf("update = %+v, accepted = %v, error = %v", event, ok, err)
	}
	fields := rawObject(event.Payload)
	frames := framesForEvent(engineEventProjection{Kind: event.Type, Message: fields["message"], Fields: fields})
	if len(frames) != 1 {
		t.Fatalf("message update produced %d frames", len(frames))
	}
	var frame map[string]any
	if err := json.Unmarshal(frames[0], &frame); err != nil {
		t.Fatal(err)
	}
	updates := AcpWireUpdates(frame, &AcpWireMappingState{})
	if len(updates) != 1 || !reflect.DeepEqual(updates[0].ToBareValue(), AcpAgentMessageChunk("beehive-assistant-1", NewAcpTextBlock("fixture reply")).ToBareValue()) {
		t.Fatalf("ACP updates = %+v", updates)
	}
}

func TestTurnEndWirePayload(t *testing.T) {
	message := agent.AgentMessage{Assistant: &agent.AssistantMessage{Model: "m", StopReason: agent.StopReasonStop}}
	result := agent.ToolResultMessage{ToolCallID: "call", ToolName: "bash", Content: []agent.ToolResultContent{agent.ToolResultText("done")}}
	for _, results := range [][]agent.ToolResultMessage{nil, {result}} {
		event, ok, err := agentEventValue(agent.AgentEvent{Kind: "turnEnd", Message: &message, ToolResults: results})
		if err != nil || !ok || event.Type != "turn_end" {
			t.Fatalf("event=%+v ok=%v err=%v", event, ok, err)
		}
		var got map[string]any
		decoder := json.NewDecoder(bytes.NewReader(event.Payload))
		decoder.UseNumber()
		if err := decoder.Decode(&got); err != nil {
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
