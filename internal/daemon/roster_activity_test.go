package daemon

import (
	"encoding/json"
	"testing"
)

func TestRosterTriggerEnvelope(t *testing.T) {
	for _, kind := range RosterSessionEventTriggers {
		payload, _ := json.Marshal(map[string]any{"type": "session_event", "event": map[string]string{"type": kind}})
		if !FrameTriggersRosterFlush(RosterOutboundFrame{OutboundType: "session_event", Payload: payload}) {
			t.Fatalf("event %s not triggered", kind)
		}
	}
	payload := []byte(`{"type":"session_closed"}`)
	if !FrameTriggersRosterFlush(RosterOutboundFrame{OutboundType: "session_event", Payload: payload}) {
		t.Fatal("close must trigger")
	}
	if FrameTriggersRosterFlush(RosterOutboundFrame{OutboundType: "side_question_event", Payload: payload}) {
		t.Fatal("non-session frame triggered")
	}
}
func TestRosterPushQueueCoalesces(t *testing.T) {
	q := NewRosterPushQueue()
	q.Push()
	q.Push()
	if !q.Next(make(chan struct{})) {
		t.Fatal("missing pending notification")
	}
	if q.Pending() {
		t.Fatal("pending should clear before flush")
	}
}
