package daemon

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestPromptAutoCompactionPolicyOrder(t *testing.T) {
	for _, tc := range []struct {
		name string
		warm bool
		want []string
	}{
		{name: "cold", want: []string{"prompt", "compact"}},
		{name: "warm", warm: true, want: []string{"compact", "prompt"}},
	} {
		t.Run(tc.name, func(t *testing.T) { checkPromptAutoCompactionPolicyOrder(t, tc.warm, tc.want) })
	}
}

func checkPromptAutoCompactionPolicyOrder(t *testing.T, warm bool, want []string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fixture plugin host uses a POSIX shell")
	}
	dir := t.TempDir()
	pluginDir := filepath.Join(dir, "plugins")
	if err := os.Mkdir(pluginDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "fixture.py"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	host := filepath.Join(dir, "plugin-host")
	if err := os.WriteFile(host, []byte(`#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"hook":"auto_compaction"'*) printf '%s\n' '{"result":{"results":[{}]}}' ;;
    *) printf '%s\n' '{"result":{"results":[]}}' ;;
  esac
done
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	t.Setenv("BEEHIVE_PLUGIN_PYTHON", host)
	t.Setenv("BEEHIVE_KERNEL_PYTHON", "/bin/false")
	script := `{"responses":["fixture reply"]}`
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir, FauxScript: &script, TelemetryDisabled: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	engine.SetAutoCompactionEnabled(true)
	if warm {
		loop, err := engine.SessionAgent(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		loop.SetMessages([]agent.AgentMessage{{Role: "assistant", Assistant: &agent.AssistantMessage{
			Timestamp: 100, API: "faux", Provider: "faux", Model: "faux-1", StopReason: agent.StopReasonStop,
			Usage: agent.Usage{Input: 100, TotalTokens: 100},
		}}})
	}
	var order []string
	engine.BindSessionOperations(nil, func(context.Context, CompactionRequest) (CompactionOutcome, error) {
		order = append(order, "compact")
		engine.autoCompactionEnabled.Store(false)
		return CompactionOutcome{Kind: "skipped", Message: "fixture completed"}, nil
	}, nil, nil)
	if err := engine.RunPrompt(context.Background(), PromptRequest{Message: "plain fixture prompt", Source: "user"}, func(event EngineEvent) bool {
		if event.Type == "user_message" {
			order = append(order, "prompt")
		}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(order, want) {
		t.Fatalf("got %v, want %v", order, want)
	}
}

type compactionFixtureTool struct{ calls *int }

func (compactionFixtureTool) Name() string                                   { return "fixture_echo" }
func (compactionFixtureTool) Description() string                            { return "Returns fixture text" }
func (compactionFixtureTool) Parameters() any                                { return map[string]any{"type": "object"} }
func (compactionFixtureTool) PrepareArguments(v any) (any, bool)             { return v, true }
func (compactionFixtureTool) AcceptsAlias(string) bool                       { return false }
func (compactionFixtureTool) ExecutionMode() (agent.ToolExecutionMode, bool) { return "", false }
func (t compactionFixtureTool) Execute(context.Context, string, any, agent.AbortSignal, agent.AgentToolUpdateCallback) (agent.AgentToolResult, error) {
	*t.calls++
	return agent.ToolResult("fixture result"), nil
}

func TestAutoCompactionResumesAfterToolRound(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture plugin host uses a POSIX shell")
	}
	dir := t.TempDir()
	pluginDir := filepath.Join(dir, "plugins")
	if err := os.Mkdir(pluginDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "fixture.py"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	host := filepath.Join(dir, "plugin-host")
	if err := os.WriteFile(host, []byte(`#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"hook":"auto_compaction"'*) printf '%s\n' '{"result":{"results":[{}]}}' ;;
    *) printf '%s\n' '{"result":{"results":[]}}' ;;
  esac
done
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	t.Setenv("BEEHIVE_PLUGIN_PYTHON", host)
	t.Setenv("BEEHIVE_KERNEL_PYTHON", "/bin/false")
	script := `{"responses":[{"content":[{"type":"toolCall","id":"fixture","name":"fixture_echo","arguments":{}}],"stopReason":"toolUse"},"final answer"]}`
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir, FauxScript: &script, TelemetryDisabled: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	loop, err := engine.SessionAgent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	engine.SetAutoCompactionEnabled(true)
	loop.SetTools([]agent.AgentTool{compactionFixtureTool{calls: &calls}})
	var order []string
	engine.BindSessionOperations(nil, func(context.Context, CompactionRequest) (CompactionOutcome, error) {
		last := loop.State().Messages
		if len(last) == 0 || last[len(last)-1].RoleName() != "toolResult" {
			t.Errorf("compaction did not run after tool result")
		}
		order = append(order, "compact")
		return CompactionOutcome{Kind: "skipped", Message: "fixture"}, nil
	}, nil, nil)
	if err := engine.RunPrompt(context.Background(), PromptRequest{Message: "fixture", Source: "user"}, func(event EngineEvent) bool {
		if event.Type == "user_message" {
			order = append(order, "prompt")
		}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || !slices.Equal(order, []string{"prompt", "compact"}) {
		t.Fatalf("calls=%d order=%v", calls, order)
	}
	last := loop.State().Messages
	if len(last) == 0 || last[len(last)-1].RoleName() != "assistant" || last[len(last)-1].Assistant.StopReason != agent.StopReasonStop {
		t.Fatal("turn did not continue to final assistant response")
	}
}

func TestAutoCompactionRequiresSessionPolicy(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	engine.autoCompactionEnabled.Store(true)
	model := types.Model{Provider: "fixture", ID: "model", ContextWindow: 10000}
	engine.providerTargetModel = &model
	loop := agent.NewAgent(agent.AgentOptions{})
	loop.SetMessages([]agent.AgentMessage{{Role: "assistant", Assistant: &agent.AssistantMessage{
		Provider: model.Provider, Model: model.ID, Timestamp: 100,
		StopReason: agent.StopReasonStop, Usage: agent.Usage{Input: 9900, TotalTokens: 9900},
	}}})
	engine.AdoptHandles(&core.SessionEngine{Session: &core.AgentSession{
		Agent: loop, Compaction: core.CompactionRuntimeSettings{Enabled: true, ReserveTokens: 1000},
	}})
	got := engine.RunAutoCompaction(context.Background() /* route */, nil, func(EngineEvent) bool {
		t.Error("compaction ran without a session policy")
		return false
	})
	if got != AutoCompactionNotDue {
		t.Fatalf("auto compaction = %v, want not due", got)
	}
}
