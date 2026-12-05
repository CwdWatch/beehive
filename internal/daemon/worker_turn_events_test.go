package daemon

import (
	"encoding/json"
	"testing"
)

func TestProjectedAbortGatingAndFrames(t *testing.T) {
	aborted := json.RawMessage(`{"role":"assistant","stopReason":"aborted"}`)
	if !isAbortedProjectedRow(engineEventProjection{Kind: "assistant_message", Message: aborted}) {
		t.Fatal("aborted assistant row not recognized")
	}
	if !isAbortSettleProjection(engineEventProjection{Kind: "tool_execution_end"}) {
		t.Fatal("tool settle must pass abort gate")
	}
	frames := eventFrames(engineEventProjection{Kind: "custom_message", Message: json.RawMessage(`{"role":"custom"}`)})
	if len(frames) != 2 {
		t.Fatalf("got %d frames", len(frames))
	}
	var first, second map[string]json.RawMessage
	_ = json.Unmarshal(frames[0], &first)
	_ = json.Unmarshal(frames[1], &second)
	if string(first["type"]) != `"message_start"` || string(second["type"]) != `"message_end"` {
		t.Fatalf("unexpected frames: %s %s", frames[0], frames[1])
	}
}

func TestWorkerTurnEventSinkAbortGateAndTurnSettle(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	events := w.Events.Subscribe()
	w.Core.AbortRequested, w.Core.TurnCancelled = true, true
	sink := newWorkerTurnEventSink(w, nil, LaneSteering)
	if sink.Emit(EngineEvent{Type: "assistant_message", Payload: json.RawMessage(`{"message":{"role":"assistant","stopReason":"end_turn"}}`)}) {
		t.Fatal("ordinary row passed abort gate")
	}
	if !sink.Emit(EngineEvent{Type: "agent_end", Payload: json.RawMessage(`{"messages":[{"role":"assistant","stopReason":"aborted"}],"aborted":true}`)}) {
		t.Fatal("aborted agent end did not pass")
	}
	settle := sink.Finish(nil)
	if settle.Kind != TurnAborted {
		t.Fatalf("settle = %#v", settle)
	}
	select {
	case frame := <-events:
		if len(frame.Payload) == 0 {
			t.Fatal("empty event payload")
		}
	default:
		t.Fatal("expected terminal session event")
	}
}
