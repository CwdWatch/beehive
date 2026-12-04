package daemon

import (
	"testing"
	"time"
)

func TestEventPumpSubscriptionCapturesEntrySequenceAtomically(t *testing.T) {
	pump := NewEventPump()
	pump.Send(SessionEventFrame([]byte("before")))
	frames, entry, unsubscribe := pump.SubscribeFrom()
	defer unsubscribe()
	if entry != 2 {
		t.Fatalf("entry sequence = %d, want 2", entry)
	}
	pump.Send(SessionEventFrame([]byte("after")))
	select {
	case frame := <-frames:
		if frame.Seq != entry || string(frame.Payload) != "after" {
			t.Fatalf("received frame %#v", frame)
		}
	case <-time.After(time.Second):
		t.Fatal("event was not delivered")
	}
}

func TestConnectionSinkWaitFlushedReleasesOnClose(t *testing.T) {
	sink := NewConnectionSink(1)
	done := make(chan struct{})
	go func() {
		sink.WaitFlushed(10)
		close(done)
	}()
	sink.MarkClosed()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wait did not release after sink closed")
	}
}
