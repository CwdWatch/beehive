package agent

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

type testAgentTool struct{}

func (testAgentTool) Name() string                             { return "echo" }
func (testAgentTool) Description() string                      { return "echo input" }
func (testAgentTool) Parameters() any                          { return map[string]any{"type": "object"} }
func (testAgentTool) PrepareArguments(v any) (any, bool)       { return nil, false }
func (testAgentTool) AcceptsAlias(string) bool                 { return false }
func (testAgentTool) ExecutionMode() (ToolExecutionMode, bool) { return "", false }
func (testAgentTool) Execute(_ context.Context, _ string, args any, _ AbortSignal, _ AgentToolUpdateCallback) (AgentToolResult, error) {
	return ToolResult("called"), nil
}
func TestRunAgentLoopExecutesToolThenContinues(t *testing.T) {
	toolCall := ToolCall{ID: "call-1", Name: "echo", Arguments: json.RawMessage(`{"value":1}`)}
	first := AssistantMessage{Content: []AssistantContent{{Type: "toolCall", ToolCall: &toolCall}}, StopReason: StopReasonToolUse, Usage: Usage{}}
	final := AssistantMessage{Content: []AssistantContent{{Type: "text", Text: &TextContent{Text: "done"}}}, StopReason: StopReasonStop, Usage: Usage{}}
	provider := NewScriptedProvider(Model{ID: "model", API: "api", Provider: "provider"})
	provider.PushTurn(ScriptedTurn{Kind: ScriptedEvents, Steps: []ScriptStep{{Event: &AssistantMessageEvent{Kind: "done", Reason: first.StopReason, Message: &first}}}})
	provider.PushTurn(ScriptedTurn{Kind: ScriptedEvents, Steps: []ScriptStep{{Event: &AssistantMessageEvent{Kind: "done", Reason: final.StopReason, Message: &final}}}})
	config := NewAgentLoopConfig(provider.model, DefaultConvertToLlm())
	ctx := AgentContext{Tools: []AgentTool{testAgentTool{}}}
	messages, err := RunAgentLoop(context.Background(), []AgentMessage{User("go")}, ctx, &config, nil, nil, provider.Stream)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 4 {
		t.Fatalf("got %d messages, want prompt, tool call, result, final", len(messages))
	}
	if messages[2].ToolResult == nil || messages[2].ToolResult.ToolCallID != "call-1" {
		t.Fatalf("tool result missing: %#v", messages[2])
	}
}

func TestRunAgentLoopAbortsDuringBlockedFollowUp(t *testing.T) {
	controller := NewAbortController()
	provider := NewScriptedProvider(Model{ID: "model", API: "api", Provider: "provider"})
	message := AssistantMessage{StopReason: StopReasonStop}
	provider.PushTurn(ScriptedTurn{Kind: ScriptedEvents, Steps: []ScriptStep{{Event: &AssistantMessageEvent{Kind: "done", Reason: message.StopReason, Message: &message}}}})
	config := NewAgentLoopConfig(provider.model, DefaultConvertToLlm())
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	config.GetFollowUpMessages = func(context.Context) ([]AgentMessage, error) {
		close(started)
		<-release
		return nil, nil
	}
	var ends []bool
	result := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	go func() {
		_, err := RunAgentLoop(ctx, []AgentMessage{User("go")}, AgentContext{}, &config, func(event AgentEvent) error {
			if event.Kind == "agentEnd" {
				ends = append(ends, event.Aborted)
			}
			return nil
		}, ptrSignal(controller.Signal()), provider.Stream)
		result <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("follow-up callback did not start")
	}
	controller.Abort()
	select {
	case err := <-result:
		if err != nil || len(ends) != 1 || !ends[0] {
			t.Fatalf("agent end abort states = %v, error = %v", ends, err)
		}
	case <-ctx.Done():
		t.Fatal("abort waited for the blocked follow-up callback")
	}
}

func TestRunAgentLoopChecksStopAfterEmptyFollowUp(t *testing.T) {
	provider := NewScriptedProvider(Model{ID: "model", API: "api", Provider: "provider"})
	message := AssistantMessage{StopReason: StopReasonStop}
	provider.PushTurn(ScriptedTurn{Kind: ScriptedEvents, Steps: []ScriptStep{{Event: &AssistantMessageEvent{Kind: "done", Reason: message.StopReason, Message: &message}}}})
	config := NewAgentLoopConfig(provider.model, DefaultConvertToLlm())
	stop := false
	config.ShouldStopBeforeTurn = func() bool { return stop }
	config.GetFollowUpMessages = func(context.Context) ([]AgentMessage, error) {
		stop = true
		return nil, nil
	}
	config.GetContinuationMessages = func(context.Context, ShouldStopAfterTurnContext, AbortSignal) ([]AgentMessage, error) {
		t.Error("continuation called after stop was requested")
		return nil, nil
	}
	if _, err := RunAgentLoop(context.Background(), []AgentMessage{User("go")}, AgentContext{}, &config, nil, nil, provider.Stream); err != nil {
		t.Fatal(err)
	}
}

func TestRunAgentLoopKeepsPartialMessageWhenAborted(t *testing.T) {
	controller := NewAbortController()
	partial := AssistantMessage{Content: []AssistantContent{{Type: "text", Text: &TextContent{Text: "partial"}}}, API: "api", Provider: "provider", Model: "model", Usage: Usage{Input: 3}}
	stream := NewEventStream()
	stream.Push(AssistantMessageEvent{Kind: "textDelta", Partial: &partial})
	updated := make(chan struct{}, 1)
	model := Model{ID: "model", API: "api", Provider: "provider"}
	config := NewAgentLoopConfig(model, DefaultConvertToLlm())
	emit := func(e AgentEvent) error {
		if e.Kind == "messageUpdate" {
			updated <- struct{}{}
		}
		return nil
	}
	result := make(chan error, 1)
	var messages []AgentMessage
	go func() {
		var err error
		messages, err = RunAgentLoop(context.Background(), []AgentMessage{User("go")}, AgentContext{}, &config, emit, ptrSignal(controller.Signal()), func(context.Context, Model, LlmContext, StreamRequestOptions) (ModelStream, error) {
			return stream, nil
		})
		result <- err
	}()
	<-updated
	controller.Abort()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	assistant := messages[len(messages)-1].Assistant
	if assistant == nil || assistant.StopReason != StopReasonAborted || assistant.ErrorMessage == nil || *assistant.ErrorMessage != ABORT_ERROR_MESSAGE {
		t.Fatalf("unexpected abort result: %#v", assistant)
	}
	if assistant.Usage.Input != 3 || assistant.Content[0].Text.Text != "partial" {
		t.Fatalf("partial response was not retained: %#v", assistant)
	}
}
