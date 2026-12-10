package daemon

import (
	"encoding/json"
	"testing"
)

func TestTurnStreamCoalescerMergesDeltas(t *testing.T) {
	coalescer := NewTurnStreamCoalescer("generation-b")
	message := AssistantSnapshot{Wire: json.RawMessage(`{"role":"assistant","text":"latest"}`)}
	if !coalescer.ParkUpdate(message, "text_delta", "hel") || !coalescer.ParkUpdate(message, "text_delta", "lo") {
		t.Fatal("park rejected")
	}
	frame, open, err := coalescer.takePending()
	if err != nil || !open {
		t.Fatalf("flush: %v, %v", open, err)
	}
	var event map[string]any
	if err := json.Unmarshal(frame, &event); err != nil {
		t.Fatal(err)
	}
	stream := event["assistantMessageEvent"].(map[string]any)
	if event["type"] != "message_update" || stream["delta"] != "hello" {
		t.Fatalf("event: %#v", event)
	}
	if frame, open, err = coalescer.takePending(); err != nil || !open || frame != nil {
		t.Fatalf("empty flush: %s %v %v", frame, open, err)
	}
	coalescer.Close()
	if _, open, _ = coalescer.takePending(); open {
		t.Fatal("closed coalescer accepted flush")
	}
}

func TestTurnStreamCoalescerReplacesOnKindSwitch(t *testing.T) {
	coalescer := NewTurnStreamCoalescer("generation-b")
	if !coalescer.ParkUpdate(AssistantSnapshot{Wire: json.RawMessage(`{"text":"think"}`)}, "thinking_delta", "think") ||
		!coalescer.ParkUpdate(AssistantSnapshot{Wire: json.RawMessage(`{"text":"answer"}`)}, "text_delta", "answer") {
		t.Fatal("park rejected")
	}
	frame, open, err := coalescer.takePending()
	if err != nil || !open {
		t.Fatalf("flush: %v, %v", open, err)
	}
	var event map[string]any
	if err := json.Unmarshal(frame, &event); err != nil {
		t.Fatal(err)
	}
	stream := event["assistantMessageEvent"].(map[string]any)
	if stream["type"] != "text_delta" || stream["delta"] != "answer" {
		t.Fatalf("stream: %#v", stream)
	}
}
