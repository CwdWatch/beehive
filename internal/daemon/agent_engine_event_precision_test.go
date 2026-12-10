package daemon

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestWorkerMessageEventPreservesIntegerPrecision(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "precision"}, nil)
	events := worker.Events.Subscribe()
	sink := newWorkerTurnEventSink(worker, nil, LaneSteering)
	defer sink.coalescer.Close()
	message := agent.AgentMessage{ToolResult: &agent.ToolResultMessage{
		ToolCallID: "call", ToolName: "test", Content: []agent.ToolResultContent{agent.ToolResultText("done")},
		Details: json.RawMessage(`{"nested":{"integer":9007199254740993}}`),
	}}
	wire, err := sessionWireValue(message)
	if err != nil {
		t.Fatal(err)
	}
	event, err := EngineEventValue("tool_result_message", map[string]any{"message": wire})
	if err != nil {
		t.Fatal(err)
	}
	if !sink.Emit(event) {
		t.Fatal("event rejected")
	}
	select {
	case frame := <-events:
		var envelope struct {
			Event struct {
				Message struct {
					Details struct {
						Nested struct {
							Integer json.Number `json:"integer"`
						} `json:"nested"`
					} `json:"details"`
				} `json:"message"`
			} `json:"event"`
		}
		if err := json.Unmarshal(frame.Payload, &envelope); err != nil {
			t.Fatal(err)
		}
		if got := envelope.Event.Message.Details.Nested.Integer.String(); got != "9007199254740993" {
			t.Fatalf("relayed integer = %s", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("message event not published")
	}
}
