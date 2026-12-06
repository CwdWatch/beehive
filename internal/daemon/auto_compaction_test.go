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
