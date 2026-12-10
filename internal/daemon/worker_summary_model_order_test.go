package daemon

import (
	"encoding/json"
	"testing"
	"time"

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
	setCreatedForTest(worker)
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

func TestPublishedServingModelDoesNotWaitForWriter(t *testing.T) {
	model := types.Model{ID: "model", Name: "Model", Api: "openai-completions", Provider: "fixture", ContextWindow: 1000}
	e := &AgentSessionEngine{modelSelection: NewModelSelectionState(EngineModelSelection{Provider: &model.Provider, Model: &model.ID}), modelRegistry: core.NewModelRegistry([]types.Model{model}, nil)}
	e.SetProviderTargetModel(&model)
	e.liveModelMu.Lock()
	done := make(chan connectionModelDetails, 1)
	go func() { done <- readConnectionModelDetails(e) }()
	select {
	case got := <-done:
		if len(got.model) == 0 {
			e.liveModelMu.Unlock()
			t.Fatal("missing model")
		}
	case <-time.After(5 * time.Second):
		e.liveModelMu.Unlock()
		t.Fatal("model reader waited for serving-model writer")
	}
	e.liveModelMu.Unlock()
}

func TestAvailableModelsDoesNotWaitForWorkerLock(t *testing.T) {
	dir := t.TempDir()
	w := NewWorker(WorkerConfig{ActiveSessionID: "session", AgentDir: dir}, nil)
	w.mutateCoreForTest(t, func(c *SessionCore) { c.Created = true; c.CWD = dir })
	release := w.holdSessionLoopForTest(t)
	defer release()
	done := make(chan DaemonResponse, 1)
	go func() { done <- w.HandleGetAvailableModels() }()
	select {
	case response := <-done:
		if !response.Success {
			t.Fatal(response.Error)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("available-model reader waited for session loop")
	}
}
