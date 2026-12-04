package agent

import (
	"context"
	"encoding/json"
	"testing"
)

type testAgentTool struct{}

func (testAgentTool) Name() string        { return "echo" }
func (testAgentTool) Description() string { return "echo input" }
func (testAgentTool) Parameters() any     { return map[string]any{"type": "object"} }
func (testAgentTool) Execute(_ context.Context, _ string, args any, _ AbortSignal) (AgentToolResult, error) {
	return ToolResult("called"), nil
}
func TestRunAgentLoopExecutesToolThenContinues(t *testing.T) {
	toolCall := ToolCall{ID: "call-1", Name: "echo", Arguments: json.RawMessage(`{"value":1}`)}
	first := AssistantMessage{Content: []AssistantContent{{Type: "toolCall", ToolCall: &toolCall}}, StopReason: StopReasonToolUse, Usage: Usage{}}
	final := AssistantMessage{Content: []AssistantContent{{Type: "text", Text: &TextContent{Text: "done"}}}, StopReason: StopReasonStop, Usage: Usage{}}
	provider := NewScriptedProvider(Model{ID: "model", API: "api", Provider: "provider"})
	provider.PushTurn(ScriptedTurn{Message: &first})
	provider.PushTurn(ScriptedTurn{Message: &final})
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
