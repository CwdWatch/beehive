package daemon

import (
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestResolveModelUsesConfiguredStartupScope(t *testing.T) {
	models := []types.Model{
		{ID: "first", Name: "First", Provider: "provider", Api: "openai-completions"},
		{ID: "second", Name: "Second", Provider: "provider", Api: "openai-completions"},
	}
	engine := &AgentSessionEngine{
		config:         AgentEngineConfig{CWD: t.TempDir(), AgentDir: t.TempDir()},
		modelSelection: NewModelSelectionState(EngineModelSelection{}),
		modelRegistry:  core.NewModelRegistry(models, []string{"provider"}),
	}
	engine.ConfigureStartupScope(StartupScope{ScopedModels: []ScopedModel{{Model: models[1]}, {Model: models[0]}}})
	got, err := engine.ResolveModel()
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "second" {
		t.Fatalf("resolved model = %s, want scoped first model", got.ID)
	}
}
