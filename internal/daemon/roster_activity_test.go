package daemon

import (
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"
)

func TestRosterPushConsumerSerializesAndCoalesces(t *testing.T) {
	done := make(chan struct{})
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var calls atomic.Int32
	queue := spawnRosterPushConsumer(func() error {
		calls.Add(1)
		started <- struct{}{}
		<-release
		return nil
	}, done)
	queue.Push()
	<-started
	for i := 0; i < 20; i++ {
		queue.Push()
	}
	select {
	case <-started:
		t.Fatal("publisher overlapped while first flush was blocked")
	default:
	}
	release <- struct{}{}
	<-started
	if got := calls.Load(); got != 2 {
		t.Fatalf("calls after coalesced burst = %d, want 2", got)
	}
	close(done)
	release <- struct{}{}
}

func TestRosterTriggerEnvelope(t *testing.T) {
	for _, kind := range RosterSessionEventTriggers {
		payload, _ := json.Marshal(map[string]any{"type": "session_event", "event": map[string]string{"type": kind}})
		if !FrameTriggersRosterFlush(RosterOutboundFrame{OutboundType: "session_event", Payload: payload}) {
			t.Fatalf("event %s not triggered", kind)
		}
	}
	for _, kind := range []string{"session_closed", "session_replaced"} {
		payload, _ := json.Marshal(map[string]string{"type": kind})
		if !FrameTriggersRosterFlush(RosterOutboundFrame{OutboundType: "session_event", Payload: payload}) {
			t.Fatalf("%s must trigger", kind)
		}
	}
	for _, event := range []string{"message_start", "message_update", "tool_execution_update", "agent_start", "goal_update"} {
		payload, _ := json.Marshal(map[string]any{"type": "session_event", "event": map[string]string{"type": event}})
		if FrameTriggersRosterFlush(RosterOutboundFrame{OutboundType: "session_event", Payload: payload}) {
			t.Fatalf("%s must not trigger", event)
		}
	}
	if FrameTriggersRosterFlush(RosterOutboundFrame{OutboundType: "side_question_event", Payload: []byte(`{"event":{"type":"message_end"}}`)}) {
		t.Fatal("non-session frame triggered")
	}
	if FrameTriggersRosterFlush(RosterOutboundFrame{OutboundType: "session_event", Payload: []byte(`{`)}) {
		t.Fatal("malformed frame triggered")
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
	q.Push()
	if !q.Next(make(chan struct{})) {
		t.Fatal("push during prior flush must schedule follow-up")
	}
	if DisabledRosterPushQueue().Next(make(chan struct{})) {
		t.Fatal("disabled queue returned work")
	}
}
func TestRosterFrameSequenceGap(t *testing.T) {
	for _, tc := range []struct {
		last, frame uint64
		gap         bool
	}{
		{last: 0, frame: 1, gap: false},
		{last: 4, frame: 5, gap: false},
		{last: 4, frame: 7, gap: true},
		{last: 8, frame: 8, gap: false},
	} {
		if got := rosterFrameSequenceGap(tc.last, tc.frame); got != tc.gap {
			t.Fatalf("rosterFrameSequenceGap(%d, %d) = %v, want %v", tc.last, tc.frame, got, tc.gap)
		}
	}
}

func TestRosterWatchersEnqueueAndStop(t *testing.T) {
	queue := NewRosterPushQueue()
	children := NewSupervisorChildSessions(nil, "", "", "")
	done := make(chan struct{})
	SpawnRunningChildrenWatch(children, queue, done)
	children.PublishRunning(true)
	if !queue.Next(done) {
		t.Fatal("running change not enqueued")
	}
	pump := NewEventPump()
	SpawnRosterActivityWatch(pump, queue, done)
	pump.Send(SessionEventFrame([]byte(`{"type":"session_event","event":{"type":"turn_start"}}`)))
	if !queue.Next(done) {
		t.Fatal("trigger frame not enqueued")
	}
	pump.Send(SessionEventFrame([]byte(`{"type":"session_event","event":{"type":"message_update"}}`)))
	select {
	case <-queue.notify:
		t.Fatal("non-trigger frame enqueued")
	case <-time.After(20 * time.Millisecond):
	}
	close(done)
}
