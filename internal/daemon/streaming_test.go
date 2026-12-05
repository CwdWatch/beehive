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

func TestTurnStreamCoalescerFlushesBeforeDirectFramesAndReplacesOnKindSwitch(t *testing.T) {
	pump := NewEventPump()
	events, _, unsubscribe := pump.SubscribeFrom()
	defer unsubscribe()
	coalescer := NewTurnStreamCoalescer("session-a", "generation-b")
	if !coalescer.ParkUpdate(AssistantSnapshot{Wire: json.RawMessage(`{"text":"think"}`)}, "thinking_delta", "think", 1) ||
		!coalescer.ParkUpdate(AssistantSnapshot{Wire: json.RawMessage(`{"text":"answer"}`)}, "text_delta", "answer", 2) {
		t.Fatal("park rejected")
	}
	coalescer.SendDirect([][]byte{[]byte(`{"event":{"type":"turn_end"}}`)}, pump)
	for i, want := range []string{"message_update", "turn_end"} {
		frame := <-events
		var envelope map[string]any
		if err := json.Unmarshal(frame.Payload, &envelope); err != nil {
			t.Fatal(err)
		}
		event := envelope["event"].(map[string]any)
		if event["type"] != want {
			t.Fatalf("frame %d event type = %v, want %s", i, event["type"], want)
		}
		if i == 0 {
			stream := event["assistantMessageEvent"].(map[string]any)
			if stream["type"] != "text_delta" || stream["delta"] != "answer" {
				t.Fatalf("stream = %#v", stream)
			}
		}
	}
}
