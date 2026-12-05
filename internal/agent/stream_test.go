package agent

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestEventStreamTerminalResolvesBeforeEndAndDrainsQueuedEvents(t *testing.T) {
	stream := NewEventStream()
	message := AssistantMessage{API: "api", Provider: "provider", Model: "model"}
	if !stream.Push(AssistantMessageEvent{Kind: "done", Message: &message}) {
		t.Fatal("terminal push failed")
	}
	result := make(chan error, 1)
	go func() { _, err := stream.Result(); result <- err }()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("terminal event did not resolve result")
	}
	stream.End(nil, nil)
	event, err := stream.NextEvent(context.Background())
	if err != nil || event == nil || event.Kind != "done" {
		t.Fatalf("queued terminal event: event=%#v err=%v", event, err)
	}
	event, err = stream.NextEvent(context.Background())
	if err != nil || event != nil {
		t.Fatalf("stream should be exhausted: event=%#v err=%v", event, err)
	}
	if stream.Push(AssistantMessageEvent{Kind: "done", Message: &message}) {
		t.Fatal("push after end succeeded")
	}
}
func TestEventStreamWithoutTerminalReturnsErrorAfterEnd(t *testing.T) {
	stream := NewEventStream()
	stream.End(nil, nil)
	_, err := stream.Result()
	if err == nil || !strings.Contains(err.Error(), "without a terminal") {
		t.Fatalf("unexpected result error: %v", err)
	}
}
