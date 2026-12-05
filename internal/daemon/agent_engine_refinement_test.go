package daemon

import (
	"context"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestHandleRefineBuildsSessionThroughAgentEngine(t *testing.T) {
	agentDir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: agentDir, AgentDir: agentDir})
	if err != nil {
		t.Fatal(err)
	}
	model := types.Model{Provider: "test", ID: "test-model"}
	engine.SetProviderTargetModel(&model)
	builds := 0
	engine.SetCoreSessionFactory(func() (types.Model, error) {
		return model, nil
	}, func(context.Context, types.Model) (any, error) {
		builds++
		return &core.SessionEngine{Session: &core.AgentSession{}}, nil
	})
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
	worker.Core.Created = true
	worker.Core.Store = &SessionFile{Header: SessionHeader{ID: "session"}, byID: map[string]int{}}

	response := worker.HandleRefine(map[string]any{})
	if response["success"] != false {
		t.Fatalf("expected the incomplete test session's refinement to fail: %+v", response)
	}
	if builds != 1 {
		t.Fatalf("core-session builds = %d, want 1", builds)
	}
}
