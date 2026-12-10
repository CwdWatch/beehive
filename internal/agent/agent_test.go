package agent

import (
	"context"
	"reflect"
	"testing"
)

func TestContinueFromCustomMessageRunsQueuedFollowUpFirst(t *testing.T) {
	provider := NewScriptedProvider(Model{ID: "model", API: "api", Provider: "provider"})
	message := AssistantMessage{StopReason: StopReasonStop}
	provider.PushTurn(ScriptedTurn{Kind: ScriptedEvents, Steps: []ScriptStep{{Event: &AssistantMessageEvent{Kind: "done", Reason: message.StopReason, Message: &message}}}})
	queued := User("queued")
	a := NewAgent(AgentOptions{
		InitialState: AgentInitialState{Model: &provider.model, Messages: []AgentMessage{{Role: "custom"}}},
		StreamFn:     provider.Stream,
		ShouldStopAfterTurn: func(_ context.Context, turn ShouldStopAfterTurnContext) (bool, error) {
			if len(turn.NewMessages) != 2 || !reflect.DeepEqual(turn.NewMessages[0], queued) {
				t.Errorf("turn messages = %#v, want queued follow-up then assistant", turn.NewMessages)
			}
			return true, nil
		},
	})
	a.FollowUp(SingleAgentMessage(queued))
	if err := a.ContinueRun(context.Background()); err != nil {
		t.Fatal(err)
	}
	if a.HasQueuedMessages() {
		t.Fatal("follow-up remained queued")
	}
}

func TestPendingMessageQueueModesKeepBatchBoundaries(t *testing.T) {
	a, b, c := User("a"), User("b"), User("c")
	one := queuedMessages{mode: QueueOneAtATime}
	one.enqueue(SingleAgentMessage(a))
	one.enqueue(AgentMessageBatch{Messages: []AgentMessage{b, c}})
	if got := one.drain(); !reflect.DeepEqual(got, []AgentMessage{a}) {
		t.Fatalf("one-at-a-time first drain = %#v", got)
	}
	if got := one.drain(); !reflect.DeepEqual(got, []AgentMessage{b, c}) {
		t.Fatalf("batch boundary lost: %#v", got)
	}
	all := queuedMessages{mode: QueueAll}
	all.enqueue(SingleAgentMessage(a))
	all.enqueue(AgentMessageBatch{Messages: []AgentMessage{b, c}})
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
