package daemon

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestSettledPromptRunsAutoCompactionPolicy(t *testing.T) {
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
	runs := 0
	engine.BindSessionOperations(nil, func(context.Context, CompactionRequest) (CompactionOutcome, error) {
		runs++
		return CompactionOutcome{Kind: "skipped", Message: "fixture completed"}, nil
	}, nil, nil)
	if err := engine.RunPrompt(context.Background(), PromptRequest{Message: "plain fixture prompt", Source: "user"}, func(EngineEvent) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if runs != 1 {
		t.Fatalf("automatic compaction attempts = %d, want one after the successful prompt", runs)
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
