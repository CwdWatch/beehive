package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestSessionEventOutboxPreservesOrderWithoutBlockingLoop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	loop := newSessionLoop(ctx, NewSessionCore("active"))
	defer func() { cancel(); <-loop.stopped }()
	entered, release := make(chan struct{}), make(chan struct{})
	received := make(chan string, 2)
	outbox := newSessionEventOutbox(func(frame OutboundFrame) {
		if string(frame.Payload) == "first" {
			close(entered)
			<-release
		}
		received <- string(frame.Payload)
	})
	first := make(chan error, 1)
	go func() {
		first <- loop.Do(context.Background(), func(*SessionCore) error { outbox.append(OutboundFrame{Payload: []byte("first")}); return nil })
	}()
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	<-entered
	second := make(chan error, 1)
	go func() {
		second <- loop.Do(context.Background(), func(*SessionCore) error { outbox.append(OutboundFrame{Payload: []byte("second")}); return nil })
	}()
	var secondErr error
	var blocked bool
	select {
	case secondErr = <-second:
	case <-time.After(time.Second):
		blocked = true
	}
	close(release)
	if blocked {
		secondErr = <-second
	}
	if secondErr != nil {
		t.Fatal(secondErr)
	}
	if blocked {
		t.Fatal("blocked event sender stalled session loop")
	}
	got := []string{<-received, <-received}
	if got[0] != "first" || got[1] != "second" {
		t.Fatalf("event order: %v", got)
	}
}

func TestSessionEventOutboxConcurrentEnqueuesSurviveSenderExit(t *testing.T) {
	const count = 500
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	loop := newSessionLoop(ctx, NewSessionCore("active"))
	defer func() { cancel(); <-loop.stopped }()
	received := make(chan string, count)
	outbox := newSessionEventOutbox(func(frame OutboundFrame) { received <- string(frame.Payload) })
	var next int
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := loop.Do(context.Background(), func(*SessionCore) error {
				next++
				outbox.append(OutboundFrame{Payload: []byte(strconv.Itoa(next))})
				return nil
			}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	for want := 1; want <= count; want++ {
		select {
		case got := <-received:
			if got != strconv.Itoa(want) {
				t.Fatalf("event %d: got %s", want, got)
			}
		case <-time.After(5 * time.Second):
			t.Fatal(fmt.Sprintf("event %d was lost", want))
		}
	}
}

func TestWorkerEventsRemainOrderedWhenSenderBlocked(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	events, _, unsubscribe := worker.Events.SubscribeFrom()
	defer unsubscribe()
	worker.Events.mu.Lock()
	done := make(chan struct{}, 2)
	go func() { worker.emitEngineWorkerEvent(map[string]any{"type": "first"}); done <- struct{}{} }()
	waitSequence := func(want uint64) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for worker.coreSnapshot().LastEventSequence < want {
			select {
			case <-deadline:
				worker.Events.mu.Unlock()
				t.Fatalf("sequence %d not allocated", want)
			default:
				runtime.Gosched()
			}
		}
	}
	waitSequence(1)
	go func() { worker.emitEngineWorkerEvent(map[string]any{"type": "second"}); done <- struct{}{} }()
	waitSequence(2)
	var completed int
	deadline := time.NewTimer(200 * time.Millisecond)
	for completed < 2 {
		select {
		case <-done:
			completed++
		case <-deadline.C:
			goto unblock
		}
	}
unblock:
	deadline.Stop()
	stalled := completed != 2
	worker.Events.mu.Unlock()
	for completed < 2 {
		<-done
		completed++
	}
	first, second := <-events, <-events
	var left, right struct {
		Event struct {
			Type string `json:"type"`
		} `json:"event"`
		Meta struct {
			Sequence uint64 `json:"sequence"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(first.Payload, &left); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(second.Payload, &right); err != nil {
		t.Fatal(err)
	}
	if left.Event.Type != "first" || right.Event.Type != "second" || left.Meta.Sequence >= right.Meta.Sequence {
		t.Fatalf("events reordered: %s then %s", first.Payload, second.Payload)
	}
	if stalled {
		t.Fatal("event publication waited for the blocked sender")
	}
}

func TestParkedStreamFlushesBeforeLaterEvent(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	events, _, unsubscribe := worker.Events.SubscribeFrom()
	defer unsubscribe()
	loop, release := worker.acquireSessionLoop()
	defer release()
	err := loop.Do(context.Background(), func(session *SessionCore) error {
		worker.activeCoalescer = NewTurnStreamCoalescer(session.Generation)
		if !worker.activeCoalescer.ParkUpdate(AssistantSnapshot{Wire: json.RawMessage(`{"role":"assistant","text":"hi"}`)}, "text_delta", "hi") {
			return fmt.Errorf("park failed")
		}
		return worker.enqueueSessionEventLocked(session, []byte(`{"type":"later"}`))
	})
	if err != nil {
		t.Fatal(err)
	}
	first, second := <-events, <-events
	var rows [2]struct {
		Event struct {
			Type   string `json:"type"`
			Stream struct {
				Delta string `json:"delta"`
			} `json:"assistantMessageEvent"`
		} `json:"event"`
		Meta struct {
			Sequence        uint64 `json:"sequence"`
			ActiveSessionID string `json:"activeSessionId"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(first.Payload, &rows[0]); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(second.Payload, &rows[1]); err != nil {
		t.Fatal(err)
	}
	if rows[0].Event.Type != "message_update" || rows[0].Event.Stream.Delta != "hi" || rows[1].Event.Type != "later" || rows[0].Meta.Sequence >= rows[1].Meta.Sequence || rows[0].Meta.ActiveSessionID != "active" {
		t.Fatalf("events: %s then %s", first.Payload, second.Payload)
	}
}
