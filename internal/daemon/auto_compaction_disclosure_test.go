package daemon

import (
	"encoding/json"
	"testing"
)

func TestAutoCompactionDisclosureProjectsMessage(t *testing.T) {
	engine := &AgentSessionEngine{}
	var events []EngineEvent
	if !engine.emitUnsuccessfulCompaction(CompactionThreshold, CompactionSkipped, "Auto-compaction skipped: fixture", nil, func(event EngineEvent) bool {
		events = append(events, event)
		return true
	}) {
		t.Fatal("emission failed")
	}
	if len(events) != 2 || events[0].Type != "custom_message" || events[1].Type != "compaction_end" {
		t.Fatalf("events: %+v", events)
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	projection := projectEngineEvent(events[0].Type, payload)
	var message map[string]any
	if err := json.Unmarshal(projection.Message, &message); err != nil {
		t.Fatalf("missing disclosure message: %v", err)
	}
	if message["content"] != "Auto-compaction skipped: fixture" || message["customType"] != "compaction_outcome" {
		t.Fatalf("message: %#v", message)
	}
	frames := eventFrames(projection)
	for _, frame := range frames {
		var projected map[string]json.RawMessage
		if err := json.Unmarshal(frame, &projected); err != nil {
			t.Fatal(err)
		}
		if !jsonEqual(projected["message"], projection.Message) {
			t.Fatalf("frame lost message: %s", frame)
		}
	}
}
