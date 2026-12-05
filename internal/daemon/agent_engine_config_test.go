package daemon

import (
	"encoding/json"
	"testing"
)

func TestCreateSessionResourcesPreservesExecutionMode(t *testing.T) {
	var resources CreateSessionResources
	if err := json.Unmarshal([]byte(`{"executionMode":"interactive"}`), &resources); err != nil {
		t.Fatal(err)
	}
	if resources.ExecutionMode == nil || *resources.ExecutionMode != "interactive" {
		t.Fatalf("execution mode = %v", resources.ExecutionMode)
	}
	var child CreateSessionResources
	if err := json.Unmarshal([]byte(`{}`), &child); err != nil {
		t.Fatal(err)
	}
	if child.ExecutionMode != nil {
		t.Fatalf("absent execution mode = %v", *child.ExecutionMode)
	}
}

func TestCreateResourcesAndStartupScopeAreSnapshotted(t *testing.T) {
	engine := &AgentSessionEngine{modelSelection: NewModelSelectionState(EngineModelSelection{})}
	prompt := "system"
	resources := CreateSessionResources{SystemPrompt: &prompt, Skills: []string{"skill"}}
	engine.ConfigureCreateResources(resources)
	prompt = "changed"
	resources.Skills[0] = "changed"
	got := engine.CreateResources()
	if got.SystemPrompt == nil || *got.SystemPrompt != "system" || got.Skills[0] != "skill" {
		t.Fatalf("resources were not snapshotted: %+v", got)
	}
	engine.modelSelection.CacheEffectiveThinking("high")
	scope := StartupScope{Patterns: []string{"provider/model"}}
	engine.ConfigureStartupScope(scope)
	scope.Patterns[0] = "changed"
	if _, ok := engine.modelSelection.EffectiveThinking(); ok {
		t.Fatal("startup scope change retained model-specific thinking")
	}
	if got := engine.StartupScope(); got == nil || got.Patterns[0] != "provider/model" {
		t.Fatalf("startup scope was not snapshotted: %+v", got)
	}
}
