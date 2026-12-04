package agent

import (
	"reflect"
	"testing"
)

func TestPendingMessageQueueModesKeepBatchBoundaries(t *testing.T) {
	a, b, c := User("a"), User("b"), User("c")
	one := queuedMessages{mode: QueueOneAtATime}
	one.enqueue(SingleAgentMessage(a))
	one.enqueue(BatchAgentMessages([]AgentMessage{b, c}))
	if got := one.drain(); !reflect.DeepEqual(got, []AgentMessage{a}) {
		t.Fatalf("one-at-a-time first drain = %#v", got)
	}
	if got := one.drain(); !reflect.DeepEqual(got, []AgentMessage{b, c}) {
		t.Fatalf("batch boundary lost: %#v", got)
	}
	all := queuedMessages{mode: QueueAll}
	all.enqueue(SingleAgentMessage(a))
	all.enqueue(BatchAgentMessages([]AgentMessage{b, c}))
	if got := all.drain(); !reflect.DeepEqual(got, []AgentMessage{a, b, c}) {
		t.Fatalf("all-mode drain = %#v", got)
	}
}
func TestAgentEventListenersRunInSubscriptionOrder(t *testing.T) {
	a := NewAgent(AgentOptions{})
	var order []int
	a.Subscribe(func(AgentEvent, AbortSignal) error { order = append(order, 1); return nil })
	a.Subscribe(func(AgentEvent, AbortSignal) error { order = append(order, 2); return nil })
	if err := a.event(AgentEvent{Kind: "agentStart"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(order, []int{1, 2}) {
		t.Fatalf("listener order = %v", order)
	}
}
func TestQueuePreviewIncludesTextPartsAndOmitsImages(t *testing.T) {
	input := AgentPromptInput{Text: stringPointer("hello"), Images: []ImageContent{{Data: "image"}}}
	messages := NormalizePromptInput(input)
	got := queuePreviews([][]AgentMessage{messages})
	if !reflect.DeepEqual(got, []string{"hello"}) {
		t.Fatalf("preview = %#v", got)
	}
}
