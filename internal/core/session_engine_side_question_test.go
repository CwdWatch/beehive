package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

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
	prior := agent.ToolResultMessage{ToolCallID: "prior", ToolName: "python_repl", Content: []agent.ToolResultContent{agent.ToolResultText("private output")}}
	release := agent.ToolResultMessage{ToolCallID: "release", ToolName: "python_repl", Content: []agent.ToolResultContent{agent.ToolResultText("release result")}, Details: map[string]any{"releaseToolOutputs": "all"}}
	rows := []agent.AgentMessage{{Role: "toolResult", ToolResult: &prior}, {Role: "toolResult", ToolResult: &release}}
	projected := ProjectLoopHistoryToolOutputReleases(rows)
	if rows[0].ToolResult.Content[0].Text.Text != "private output" {
		t.Fatal("projection mutated source history")
	}
	if len(projected) != 2 || projected[0].ToolResult.Content[0].Text.Text != RELEASED_TOOL_OUTPUT_PLACEHOLDER || projected[0].ToolResult.Details != nil || projected[1].ToolResult.Content[0].Text.Text != "release result" {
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
	historyChanges := 0
	parent := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Model: &model, SystemPrompt: ptrSide("main"), Messages: []agent.AgentMessage{agent.User("main context")}}, StreamFn: stream, MessageHistoryChanged: func([]agent.AgentMessage) { historyChanges++ }})
	historyChanges = 0
	seen := ""
	result := RunSideQuestion(context.Background(), parent, stream, "question", nil, ProviderRetryPolicy{}, agent.Never(), func(s string) bool { seen = s; return true })
	if result.Status != SideQuestionComplete || result.Answer != "answer" || seen != "answer" {
		t.Fatalf("result=%+v partial=%q", result, seen)
	}
	if len(parent.State().Messages) != 1 || historyChanges != 0 {
		t.Fatalf("side thread mutated parent history or invoked its hook: rows=%d hook=%d", len(parent.State().Messages), historyChanges)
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
	replay := string(b)
	if !strings.Contains(replay, "first") || !strings.Contains(replay, "answer") || strings.Count(replay, "deactivated in this side thread") != 1 {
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

func TestSideQuestionExternalAbortStopsStalledStream(t *testing.T) {
	model := agent.Model{ID: "m", Name: "m", API: "openai-completions", Provider: "test", ContextWindow: 1000, MaxTokens: 100}
	provider := agent.NewScriptedProvider(model)
	provider.PushStalledTurn("partial answer")
	stream := func(ctx context.Context, m agent.Model, l agent.LlmContext, o agent.StreamRequestOptions) (agent.ModelStream, error) {
		return provider.Stream(ctx, m, l, o)
	}
	parent := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Model: &model}, StreamFn: stream})
	controller := agent.NewAbortController()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	partialDelivered := make(chan struct{})
	resultCh := make(chan SideQuestionResult, 1)
	go func() {
		resultCh <- RunSideQuestion(ctx, parent, stream, "question", nil, ProviderRetryPolicy{}, controller.Signal(), func(text string) bool {
			if text == "partial answer" {
				close(partialDelivered)
			}
			return true
		})
	}()
	select {
	case <-partialDelivered:
	case <-ctx.Done():
		t.Fatalf("partial answer was not delivered: %v", ctx.Err())
	}
	controller.Abort()
	select {
	case result := <-resultCh:
		if result.Status != SideQuestionCancelled || result.Answer != "partial answer" {
			t.Fatalf("result=%+v", result)
		}
	case <-ctx.Done():
		t.Fatalf("side question did not stop after abort: %v", ctx.Err())
	}
}

func TestSideQuestionMissingModelFails(t *testing.T) {
	parent := agent.NewAgent(agent.AgentOptions{})
	result := RunSideQuestion(context.Background(), parent, nil, "question", nil, ProviderRetryPolicy{}, agent.Never(), nil)
	if result.Status != SideQuestionError || result.ErrorMessage == nil || *result.ErrorMessage != "Select a model before asking a side question" {
		t.Fatalf("result=%+v", result)
	}
}

func TestSideQuestionRetryExhaustionFails(t *testing.T) {
	model := agent.Model{ID: "m", Name: "m", API: "openai-completions", Provider: "test", ContextWindow: 1000, MaxTokens: 100}
	provider := agent.NewScriptedProvider(model)
	provider.PushStreamFailureTurn("", "stream broke")
	provider.PushStreamFailureTurn("", "stream broke again")
	stream := func(ctx context.Context, m agent.Model, l agent.LlmContext, o agent.StreamRequestOptions) (agent.ModelStream, error) {
		return provider.Stream(ctx, m, l, o)
	}
	parent := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Model: &model}, StreamFn: stream})
	policy := ProviderRetryPolicy{Enabled: true, MaxRetries: 1, BaseDelayMS: 1, MaxRetryDelayMS: 1000, MaxDelayMS: UnboundedBackoffMS}
	result := RunSideQuestion(context.Background(), parent, stream, "question", nil, policy, agent.Never(), nil)
	if result.Status != SideQuestionError || len(provider.Calls()) != 2 {
		t.Fatalf("result=%+v calls=%d", result, len(provider.Calls()))
	}
}

func TestSideQuestionUsesParentSessionAndSSE(t *testing.T) {
	model := agent.Model{ID: "m", Name: "m", API: "openai-completions", Provider: "test"}
	observed := false
	stream := func(_ context.Context, _ agent.Model, _ agent.LlmContext, o agent.StreamRequestOptions) (agent.ModelStream, error) {
		observed = o.SessionID != nil && *o.SessionID == "parent" && o.Transport != nil && *o.Transport == agent.TransportSSE
		p := agent.NewScriptedProvider(model)
		p.PushTextTurn("ok")
		return p.Stream(context.Background(), model, agent.LlmContext{}, o)
	}
	id := "parent"
	parent := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Model: &model}, SessionID: &id})
	result := RunSideQuestion(context.Background(), parent, stream, "q", nil, ProviderRetryPolicy{}, agent.Never(), nil)
	if result.Status != SideQuestionComplete || !observed {
		t.Fatalf("result=%+v observed=%v", result, observed)
	}
}

type sideQuestionTool struct{ executed bool }

func (*sideQuestionTool) Name() string                       { return "echo" }
func (*sideQuestionTool) Description() string                { return "echo" }
func (*sideQuestionTool) Parameters() any                    { return map[string]any{"type": "object"} }
func (*sideQuestionTool) PrepareArguments(v any) (any, bool) { return v, true }
func (*sideQuestionTool) AcceptsAlias(string) bool           { return false }
func (*sideQuestionTool) ExecutionMode() (agent.ToolExecutionMode, bool) {
	return agent.ToolExecutionSequential, true
}
func (t *sideQuestionTool) Execute(context.Context, string, any, agent.AbortSignal, agent.AgentToolUpdateCallback) (agent.AgentToolResult, error) {
	t.executed = true
	return agent.ToolResult("ran"), nil
}

func TestSideQuestionBlocksToolsAndCapsAtThreeTurns(t *testing.T) {
	model := agent.Model{ID: "m", Name: "m", API: "openai-completions", Provider: "test", ContextWindow: 1000, MaxTokens: 100}
	provider := agent.NewScriptedProvider(model)
	for i := 0; i < 3; i++ {
		provider.PushToolCallTurn(nil, []agent.ScriptToolCall{{ID: "call", Name: "echo", Arguments: map[string]any{}}})
	}
	tool := &sideQuestionTool{}
	stream := func(ctx context.Context, m agent.Model, l agent.LlmContext, o agent.StreamRequestOptions) (agent.ModelStream, error) {
		return provider.Stream(ctx, m, l, o)
	}
	var historyChanges, stopBeforeCalls, continuationCalls, toolLandingCalls, afterToolCalls int
	parent := agent.NewAgent(agent.AgentOptions{
		InitialState: agent.AgentInitialState{Model: &model, Tools: []agent.AgentTool{tool}},
		StreamFn:     stream,
		MessageHistoryChanged: func([]agent.AgentMessage) {
			historyChanges++
		},
		ShouldStopBeforeTurn: func() bool {
			stopBeforeCalls++
			return true
		},
		GetContinuationMessages: func(context.Context, agent.ShouldStopAfterTurnContext, agent.AbortSignal) ([]agent.AgentMessage, error) {
			continuationCalls++
			return nil, nil
		},
		ToolResultLanding: func(*agent.ToolResultMessage, []agent.AgentMessage, []agent.ToolResultMessage, agent.Model) {
			toolLandingCalls++
		},
		AfterToolCall: func(context.Context, agent.AfterToolCallContext, agent.AbortSignal) (*agent.AfterToolCallResult, error) {
			afterToolCalls++
			return nil, nil
		},
	})
	initialHistoryChanges := historyChanges
	result := RunSideQuestion(context.Background(), parent, stream, "q", nil, ProviderRetryPolicy{}, agent.Never(), nil)
	if result.Status != SideQuestionComplete || len(provider.Calls()) != 3 || tool.executed {
		t.Fatalf("result=%+v calls=%d executed=%v", result, len(provider.Calls()), tool.executed)
	}
	if historyChanges != initialHistoryChanges || stopBeforeCalls != 0 || continuationCalls != 0 || toolLandingCalls != 0 || afterToolCalls != 0 {
		t.Fatalf("parent callbacks were run by side question: history=%d stopBefore=%d continuation=%d landing=%d afterTool=%d", historyChanges, stopBeforeCalls, continuationCalls, toolLandingCalls, afterToolCalls)
	}
}
