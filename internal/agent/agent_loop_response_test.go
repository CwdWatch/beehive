package agent

import (
	"context"
	"reflect"
	"testing"
	"time"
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

type contextBoundStream struct {
	*EventStream
	providerContext      context.Context
	contextActiveAtClose bool
}

func (s *contextBoundStream) NextEvent(ctx context.Context) (*AssistantMessageEvent, error) {
	if err := s.providerContext.Err(); err != nil {
		return nil, err
	}
	return s.EventStream.NextEvent(ctx)
}

func (s *contextBoundStream) Close() {
	s.contextActiveAtClose = s.providerContext.Err() == nil
	s.EventStream.Close()
}

func TestStreamAssistantResponseKeepsProviderContextUntilStreamClose(t *testing.T) {
	model := Model{ID: "m", API: "a", Provider: "p"}
	config := NewAgentLoopConfig(model, DefaultConvertToLlm())
	final := AssistantMessage{API: "a", Provider: "p", Model: "m", Usage: Usage{}, Content: []AssistantContent{{Type: "text", Text: &TextContent{Text: "done"}}}, StopReason: StopReasonStop}
	stream := &contextBoundStream{EventStream: NewEventStream()}
	stream.Push(AssistantMessageEvent{Kind: "done", Message: &final})
	stream.End(&final, nil)
	current := AgentContext{}
	_, err := StreamAssistantResponse(context.Background(), &current, &config, nil, nil, func(ctx context.Context, _ Model, _ LlmContext, _ StreamRequestOptions) (ModelStream, error) {
		stream.providerContext = ctx
		return stream, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !stream.contextActiveAtClose {
		t.Fatal("provider context was canceled before stream close")
	}
	if stream.providerContext.Err() == nil {
		t.Fatal("provider context was not canceled after stream close")
	}
}

type waitingContextStream struct {
	providerContext context.Context
	started         chan struct{}
	closed          bool
}

func (s *waitingContextStream) NextEvent(ctx context.Context) (*AssistantMessageEvent, error) {
	close(s.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

func (s *waitingContextStream) Result() (AssistantMessage, error) {
	return AssistantMessage{}, nil
}

func (s *waitingContextStream) Close() {
	s.closed = true
}

func TestStreamAssistantResponseAbortCancelsProviderContext(t *testing.T) {
	model := Model{ID: "m", API: "a", Provider: "p"}
	config := NewAgentLoopConfig(model, DefaultConvertToLlm())
	controller := NewAbortController()
	stream := &waitingContextStream{started: make(chan struct{})}
	result := make(chan error, 1)
	go func() {
		_, err := StreamAssistantResponse(context.Background(), &AgentContext{}, &config, &controller.signal, nil, func(ctx context.Context, _ Model, _ LlmContext, _ StreamRequestOptions) (ModelStream, error) {
			stream.providerContext = ctx
			return stream, nil
		})
		result <- err
	}()
	<-stream.started
	controller.Abort()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("stream response did not stop after abort")
	}
	if stream.providerContext.Err() == nil {
		t.Fatal("provider context was not canceled after abort")
	}
	if !stream.closed {
		t.Fatal("stream was not closed after abort")
	}
}
