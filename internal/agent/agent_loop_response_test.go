package agent

import (
	"context"
	"reflect"
	"testing"
)

func TestStreamAssistantResponseTransformsOnlyProviderCopyAndCommitsEvents(t *testing.T) {
	model := Model{ID: "m", API: "a", Provider: "p"}
	config := NewAgentLoopConfig(model, DefaultConvertToLlm())
	config.TransformContext = func(_ context.Context, _ []AgentMessage, _ AbortSignal) ([]AgentMessage, error) { return nil, nil }
	initial := []AgentMessage{User("hello")}
	current := AgentContext{Messages: append([]AgentMessage(nil), initial...)}
	partial := AssistantMessage{API: "a", Provider: "p", Model: "m", Usage: Usage{}}
	final := AssistantMessage{API: "a", Provider: "p", Model: "m", Usage: Usage{}, Content: []AssistantContent{{Type: "text", Text: &TextContent{Text: "done"}}}, StopReason: StopReasonStop}
	stream := NewEventStream()
	stream.Push(AssistantMessageEvent{Kind: "start", Partial: &partial})
	stream.Push(AssistantMessageEvent{Kind: "textDelta", Partial: &final})
	stream.Push(AssistantMessageEvent{Kind: "done", Message: &final})
	stream.End(&final, nil)
	var events []string
	result, err := StreamAssistantResponse(context.Background(), &current, &config, nil, func(e AgentEvent) error { events = append(events, e.Kind); return nil }, func(context.Context, Model, LlmContext, StreamRequestOptions) (ModelStream, error) {
		return stream, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Content[0].Text.Text != "done" {
		t.Fatalf("result=%#v", result)
	}
	if !reflect.DeepEqual(events, []string{"messageStart", "messageUpdate", "messageEnd"}) {
		t.Fatalf("events=%v", events)
	}
	if len(current.Messages) != 2 || current.Messages[0].User == nil || current.Messages[1].Assistant == nil {
		t.Fatalf("context mutation lost: %#v", current.Messages)
	}
}
