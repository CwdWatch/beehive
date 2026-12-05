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

func TestAssistantSnapshotIntoWirePrefersWireAndCopiesPayload(t *testing.T) {
	wire := json.RawMessage(`{"role":"assistant","text":"wire"}`)
	snapshot := AssistantSnapshot{Wire: wire, Loop: json.RawMessage(`{"role":"assistant","text":"loop"}`)}
	got := snapshot.IntoWire()
	if string(got) != string(wire) {
		t.Fatalf("wire payload %s", got)
	}
	got[0] = ' '
	if string(wire) != `{"role":"assistant","text":"wire"}` {
		t.Fatalf("returned payload aliases snapshot: %s", wire)
	}
}

func TestAssistantSnapshotIntoWireUsesLoopAndRejectsInvalidJSON(t *testing.T) {
	loop := json.RawMessage(`{"role":"assistant","text":"loop"}`)
	if got := (AssistantSnapshot{Loop: loop}).IntoWire(); string(got) != string(loop) {
		t.Fatalf("loop payload %s", got)
	}
	if got := (AssistantSnapshot{Loop: json.RawMessage(`{`)}).IntoWire(); got != nil {
		t.Fatalf("invalid loop payload %s", got)
	}
}

func TestSideQuestionOutcomeExposesTerminalWireValues(t *testing.T) {
	complete := SideQuestionOutcome{Kind: SideQuestionOutcomeComplete, AnswerText: "answer"}
	if complete.Answer() != "answer" || complete.StatusString() != SideQuestionStatusComplete || complete.ErrorMessage() != nil {
		t.Fatalf("complete outcome %#v", complete)
	}
	aborted := SideQuestionOutcome{Kind: SideQuestionOutcomeAborted, AnswerText: "partial"}
	if aborted.Answer() != "partial" || aborted.StatusString() != SideQuestionStatusCancelled || aborted.ErrorMessage() != nil {
		t.Fatalf("aborted outcome %#v", aborted)
	}
	failed := SideQuestionOutcome{Kind: SideQuestionOutcomeFailed, AnswerText: "partial", FailureText: "provider failed"}
	errorMessage := failed.ErrorMessage()
	if failed.Answer() != "partial" || failed.StatusString() != SideQuestionStatusError || errorMessage == nil || *errorMessage != "provider failed" {
		t.Fatalf("failed outcome %#v, error %v", failed, errorMessage)
	}
}
