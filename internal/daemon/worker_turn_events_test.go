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
