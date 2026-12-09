package daemon

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestWorkerSessionCommandsDoNotEnterModelTurn(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir, TelemetryDisabled: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	model := types.Model{ID: "fixture", Provider: "fixture", Api: "openai-completions"}
	manager := core.Persisted(dir, dir)
	live := &core.SessionEngine{Session: core.NewAgentSession(agent.NewAgent(agent.AgentOptions{}), manager, nil), GoalDriver: core.NewGoalDriver()}
	engine.SetCoreSessionFactory(func() (types.Model, error) { return model, nil }, func(context.Context, types.Model) (any, error) { return live, nil })
	worker := NewWorker(WorkerConfig{AgentDir: dir, ActiveSessionID: "fixture"}, engine)
	worker.Core.Created = true
	if err := worker.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(worker.Stop)
	if result := worker.HandlePrompt(json.RawMessage(`{"message":"/autonomous on"}`), true); !result.Success {
		t.Fatalf("autonomous: %+v", result)
	}
	if !engine.AutonomousStatus().Enabled {
		t.Fatal("autonomous not enabled")
	}
	if result := worker.HandlePrompt(json.RawMessage(`{"message":"/refine rollback"}`), true); result.Success {
		t.Fatalf("invalid refine unexpectedly succeeded: %+v", result)
	}
}
