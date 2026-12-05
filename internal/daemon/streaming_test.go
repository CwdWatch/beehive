package daemon

import (
	"encoding/json"
	"testing"
)

func TestTurnStreamCoalescerUsesCanonicalMetadataAndMergedDeltas(t *testing.T) {
	pump := NewEventPump()
	events, _, unsubscribe := pump.SubscribeFrom()
	defer unsubscribe()
	coalescer := NewTurnStreamCoalescer("session-a", "generation-b")
	message := AssistantSnapshot{Wire: json.RawMessage(`{"role":"assistant","text":"latest"}`)}
	if !coalescer.ParkUpdate(message, "text_delta", "hel", 5) || !coalescer.ParkUpdate(message, "text_delta", "lo", 6) {
		t.Fatal("park rejected")
	}
	if !coalescer.FlushPending(pump) {
		t.Fatal("flush rejected")
	}
	frame := <-events
	var envelope map[string]any
	if err := json.Unmarshal(frame.Payload, &envelope); err != nil {
		t.Fatal(err)
	}
	meta := envelope["meta"].(map[string]any)
	cursor := meta["cursor"].(map[string]any)
	event := envelope["event"].(map[string]any)
	stream := event["assistantMessageEvent"].(map[string]any)
	if meta["id"] != "session-a:6" || meta["activeSessionId"] != "session-a" || meta["sequence"] != float64(6) || cursor["generation"] != "generation-b" || cursor["sequence"] != float64(6) || meta["protocol"] == nil || meta["emittedAt"] == nil || stream["delta"] != "hello" {
		t.Fatalf("envelope=%#v", envelope)
	}
	if coalescer.FlushPending(pump) != true {
		t.Fatal("open coalescer rejected empty flush")
	}
	coalescer.Close()
	if coalescer.FlushPending(pump) {
		t.Fatal("closed coalescer accepted flush")
	}
}
