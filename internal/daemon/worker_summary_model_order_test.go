package daemon

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestGetStateLiveModelWireOrder(t *testing.T) {
	model := types.Model{ID: "fixture-id", Name: "Fixture", Api: "openai-completions", Provider: "fixture", Reasoning: true, ContextWindow: 12000}
	engine := &AgentSessionEngine{
		modelSelection: NewModelSelectionState(EngineModelSelection{Provider: &model.Provider, Model: &model.ID}),
		modelRegistry:  core.NewModelRegistry([]types.Model{model}, nil),
	}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
	worker.Core.Created = true
	response := worker.HandleGetState()
	if !response.Success {
		t.Fatalf("get_state failed: %v", response.Error)
	}
	raw, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	want := `{"id":"fixture-id","name":"Fixture","api":"openai-completions","provider":"fixture","reasoning":true,"contextWindow":12000}`
	if got := string(data["model"]); got != want {
		t.Fatalf("model = %s, want %s", got, want)
	}
}
