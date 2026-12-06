package daemon

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestProductionPromptConsumesRequestedCompaction(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"test\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer provider.Close()
	dir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir, Provider: new("local"), Model: new("fixture"), APIKey: new("fixture"), TelemetryDisabled: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		engine.Close()
		if h := engine.BuiltHandles(); h != nil && h.Session != nil && h.Session.Provisioner != nil {
			h.Session.Provisioner.KillAndWait()
		}
	}()
	model := types.Model{Provider: "local", ID: "fixture", Name: "Fixture", Api: "openai-completions", BaseURL: provider.URL, Input: []types.ModelInput{"text"}, ContextWindow: 100000, MaxTokens: 1000}
	engine.SetModelRegistry(core.NewModelRegistryWithAuth([]types.Model{model}, engine.requestAuthStore()))
	var instructions *string
	engine.BindSessionOperations(nil, func(_ context.Context, request CompactionRequest) (CompactionOutcome, error) {
		instructions = request.CustomInstructions
		return CompactionOutcome{Kind: "skipped", Message: "fixture"}, nil
	}, nil, nil)
	var events []string
	var compactionStart, compactionEnd string
	err = engine.RunPrompt(context.Background(), PromptRequest{Message: "hello", Source: "user"}, func(event EngineEvent) bool {
		events = append(events, event.Type)
		if event.Type == "compaction_start" {
			compactionStart = string(event.Payload)
		}
		if event.Type == "compaction_end" {
			compactionEnd = string(event.Payload)
		}
		if event.Type == "assistant_message" {
			engine.BuiltHandles().AutonomousBoundary.TurnBoundary.ScheduleCompaction(new("retain detail"))
		}
		return true
	})
	if err != nil || instructions == nil || *instructions != "retain detail" || engine.BuiltHandles().AutonomousBoundary.TurnBoundary.CompactionScheduled() {
		t.Fatalf("error=%v instructions=%v events=%v", err, instructions, events)
	}
	if want := `{"customInstructions":"retain detail","reason":"requested","type":"compaction_start"}`; compactionStart != want {
		t.Errorf("start = %s, want %s", compactionStart, want)
	}
	if want := `{"aborted":false,"errorMessage":"Requested compaction skipped: fixture","errorSeverity":"warning","reason":"requested","type":"compaction_end","willRetry":false}`; compactionEnd != want {
		t.Errorf("end = %s, want %s", compactionEnd, want)
	}
}
