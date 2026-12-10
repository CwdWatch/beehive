package daemon

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestContextHealthDuringSessionAdoption(t *testing.T) {
	engine := &AgentSessionEngine{modelSelection: NewModelSelectionState(EngineModelSelection{})}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
	setCreatedForTest(worker)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Store = NewSessionFile("", nil, 0)
	})
	built := &core.SessionEngine{ToolOutputStats: core.NewToolOutputAccounting().Stats}
	engine.SetCoreSessionFactory(nil, func(context.Context, types.Model) (any, error) { return built, nil })
	entered := make(chan struct{})
	resume := make(chan struct{})
	engine.SetSessionAdoptionHooks(func(any) error { close(entered); <-resume; return nil }, nil)
	done := make(chan error, 1)
	go func() { done <- engine.EnsureCoreSessionAsync(context.Background(), types.Model{}) }()
	defer func() {
		close(resume)
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("session build: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("session build did not finish")
		}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("adoption did not start")
	}
	response := worker.DispatchCommand(context.Background(), "get_state", nil)
	if !response.Success {
		t.Fatalf("get_state: %+v", response)
	}
	data, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	var summary struct {
		ContextHealth struct {
			ToolOutputTokens        *uint64 `json:"toolOutputTokens"`
			ToolResultsSinceRelease *uint64 `json:"toolResultsSinceRelease"`
		} `json:"contextHealth"`
	}
	if err := json.Unmarshal(data, &summary); err != nil {
		t.Fatal(err)
	}
	if summary.ContextHealth.ToolOutputTokens == nil || summary.ContextHealth.ToolResultsSinceRelease == nil {
		t.Fatalf("adopted session missing retained output during adoption: %s", data)
	}
}
