package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	agent "github.com/csmoke66/beehive/internal/agent"
)

func TestSideQuestionPromptMarksFirstTurnOnly(t *testing.T) {
	first := SideQuestionPrompt("why?", true)
	follow := SideQuestionPrompt("again", false)
	if first == follow || first[:len("<side_question>\n")] != "<side_question>\n" {
		t.Fatalf("unexpected prompts: %q %q", first, follow)
	}
	if got := SideQuestionPrompt("again", false); got != "<side_question>\nagain\n</side_question>" {
		t.Fatalf("follow-up prompt = %q", got)
	}
}

func TestSideQuestionProjectionPreservesReleasedToolHistorySemantics(t *testing.T) {
	details := map[string]any{"releaseToolOutputs": "all"}
	result := agent.ToolResultMessage{ToolCallID: "call", ToolName: "python_repl", Content: []agent.ToolResultContent{agent.ToolResultText("private output")}, Details: details}
	rows := []agent.AgentMessage{{Role: "toolResult", ToolResult: &result}}
	projected := ProjectLoopHistoryToolOutputReleases(rows)
	if rows[0].ToolResult.Content[0].Text.Text != "private output" {
		t.Fatal("projection mutated source history")
	}
	if len(projected) != 1 || projected[0].ToolResult.Content[0].Text.Text != RELEASED_TOOL_OUTPUT_PLACEHOLDER || projected[0].ToolResult.Details != nil {
		t.Fatalf("bad projection: %#v", projected)
	}
}

func TestSideQuestionAssistantTextJoinsOnlyTextBlocks(t *testing.T) {
	m := &agent.AssistantMessage{Content: []agent.AssistantContent{{Type: "text", Text: &agent.TextContent{Text: "a"}}, {Type: "thinking", Thinking: &agent.ThinkingContent{Thinking: "hidden"}}, {Type: "text", Text: &agent.TextContent{Text: "b"}}}}
	if got := assistantText(m); got != "ab" {
		t.Fatalf("assistant text = %q", got)
	}
}

func TestSideQuestionRunClonesStateAndEmitsPartial(t *testing.T) {
	model := agent.Model{ID: "m", Name: "m", API: "openai-completions", Provider: "test", BaseURL: "http://localhost", ContextWindow: 1000, MaxTokens: 100}
	provider := agent.NewScriptedProvider(model)
	provider.PushTextTurn("answer")
	stream := func(ctx context.Context, m agent.Model, l agent.LlmContext, o agent.StreamRequestOptions) (agent.ModelStream, error) {
		return provider.Stream(ctx, m, l, o)
	}
	parent := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Model: &model, SystemPrompt: ptrSide("main"), Messages: []agent.AgentMessage{agent.User("main context")}}, StreamFn: stream})
	seen := ""
	result := RunSideQuestion(context.Background(), parent, stream, "question", nil, ProviderRetryPolicy{}, agent.Never(), func(s string) bool { seen = s; return true })
	if result.Status != SideQuestionComplete || result.Answer != "answer" || seen != "answer" {
		t.Fatalf("result=%+v partial=%q", result, seen)
	}
	if len(parent.State().Messages) != 1 {
		t.Fatal("side thread mutated parent history")
	}
	if len(provider.Calls()) != 1 || len(provider.Calls()[0].Messages) < 2 {
		t.Fatal("side prompt did not include cloned context")
	}
}
func ptrSide(s string) *string { return &s }

func TestSideQuestionReplaysPreviousTurnsWithoutInstructionDuplication(t *testing.T) {
	model := agent.Model{ID: "m", Name: "m", API: "openai-completions", Provider: "test", ContextWindow: 1000, MaxTokens: 100}
	provider := agent.NewScriptedProvider(model)
	provider.PushTextTurn("next")
	stream := func(ctx context.Context, m agent.Model, l agent.LlmContext, o agent.StreamRequestOptions) (agent.ModelStream, error) {
		return provider.Stream(ctx, m, l, o)
	}
	parent := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Model: &model}, StreamFn: stream})
	result := RunSideQuestion(context.Background(), parent, stream, "follow-up", []SideQuestionTurn{{Question: "first", Answer: "answer"}}, ProviderRetryPolicy{}, agent.Never(), nil)
	if result.Status != SideQuestionComplete || result.Answer != "next" {
		t.Fatalf("result=%+v", result)
	}
	b, _ := json.Marshal(provider.Calls()[0].Messages)
	if !strings.Contains(string(b), "first") || !strings.Contains(string(b), "answer") || strings.Contains(string(b), "deactivated in this side thread") {
		t.Fatalf("bad replay: %s", b)
	}
}

func TestSideQuestionSinkCancellationReturnsPartialAnswer(t *testing.T) {
	model := agent.Model{ID: "m", Name: "m", API: "openai-completions", Provider: "test", ContextWindow: 1000, MaxTokens: 100}
	provider := agent.NewScriptedProvider(model)
	provider.PushStalledTurn("partial")
	stream := func(ctx context.Context, m agent.Model, l agent.LlmContext, o agent.StreamRequestOptions) (agent.ModelStream, error) {
		return provider.Stream(ctx, m, l, o)
	}
	parent := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Model: &model}, StreamFn: stream})
	result := RunSideQuestion(context.Background(), parent, stream, "question", nil, ProviderRetryPolicy{}, agent.Never(), func(string) bool { return false })
	if result.Status != SideQuestionCancelled || result.Answer != "partial" {
		t.Fatalf("result=%+v", result)
	}
}

func TestSideQuestionRetriesProviderStreamFailure(t *testing.T) {
	model := agent.Model{ID: "m", Name: "m", API: "openai-completions", Provider: "test", ContextWindow: 1000, MaxTokens: 100}
	provider := agent.NewScriptedProvider(model)
	provider.PushStreamFailureTurn("partial", "stream broke")
	provider.PushTextTurn("recovered")
	stream := func(ctx context.Context, m agent.Model, l agent.LlmContext, o agent.StreamRequestOptions) (agent.ModelStream, error) {
		return provider.Stream(ctx, m, l, o)
	}
	parent := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Model: &model}, StreamFn: stream})
	policy := ProviderRetryPolicy{Enabled: true, MaxRetries: 1, BaseDelayMS: 1, MaxRetryDelayMS: 1000, MaxDelayMS: UnboundedBackoffMS}
	result := RunSideQuestion(context.Background(), parent, stream, "retry", nil, policy, agent.Never(), nil)
	if result.Status != SideQuestionComplete || result.Answer != "recovered" || len(provider.Calls()) != 2 {
		t.Fatalf("result=%+v calls=%d", result, len(provider.Calls()))
	}
}
