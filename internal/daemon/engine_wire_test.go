package daemon

import (
	"encoding/json"
	"testing"
)

func TestEngineEventValuePreservesNestedPayload(t *testing.T) {
	event, err := EngineEventValue("tool_execution_start", map[string]any{"toolCallId": "call-1", "args": map[string]any{"cmd": "pwd"}})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Type    string         `json:"type"`
		Payload map[string]any `json:"payload"`
	}
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if got.Type != "tool_execution_start" || got.Payload["toolCallId"] != "call-1" {
		t.Fatalf("event %s", encoded)
	}
	args, ok := got.Payload["args"].(map[string]any)
	if !ok || args["cmd"] != "pwd" {
		t.Fatalf("args %#v", got.Payload["args"])
	}
}

func TestSideQuestionEventValueOmitsOptionalError(t *testing.T) {
	request := SideQuestionRequest{ID: "q1", Question: "why?"}
	withoutError := SideQuestionEventValue(request, "answer", SideQuestionStatusComplete, nil)
	if _, ok := withoutError["errorMessage"]; ok {
		t.Fatalf("unexpected errorMessage: %#v", withoutError)
	}
	message := "provider failed"
	withError := SideQuestionEventValue(request, "partial", SideQuestionStatusError, &message)
	if withError["id"] != "q1" || withError["answer"] != "partial" || withError["errorMessage"] != message {
		t.Fatalf("event %#v", withError)
	}
}
