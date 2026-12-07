package cli

import (
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestSessionCommandGoalContinuationPublishesFailureBeforeIdle(t *testing.T) {
	model := agent.Model{ID: "test", Provider: "test", API: "openai-completions", ContextWindow: 100000, MaxTokens: 1000}
	provider := agent.NewScriptedProvider(model)
	provider.PushStreamFailureTurn("", "fixture failure")
	manager := core.NewSessionManager(t.TempDir())
	loop := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Model: &model}, StreamFn: provider.Stream})
	driver := core.NewGoalDriver()
	state, err := driver.Start(manager, "finish the task", nil)
	if err != nil {
		t.Fatal(err)
	}
	engine := &core.SessionEngine{Session: core.NewAgentSession(loop, manager, nil), GoalDriver: driver, TurnBoundary: core.NewTurnBoundaryRequests()}
	var events []map[string]any
	surface := NewPrintGoalSurface(true, func(event map[string]any) { events = append(events, event) })
	surface.SeedPublishBaseline(engine)
	sub := surface.WireAccounting(engine, loop)
	defer sub.Unsubscribe()
	row := core.GoalContextMessage(state, core.GoalContextContinuation)
	if err := surface.runSessionCommandContinuation(t.Context(), engine, newTurnBoundary(false), types.Model{ContextWindow: 100000}, nil, &row); err != nil {
		t.Fatal(err)
	}
	goalIndex, idleIndex := -1, -1
	for i, event := range events {
		if event["type"] == "goal_update" {
			goalIndex = i
		}
		if event["type"] == "session_action_update" {
			actions := event["actions"].(map[string]any)
			if _, active := actions["active"]; !active {
				idleIndex = i
			}
		}
	}
	if goalIndex < 0 || idleIndex <= goalIndex {
		t.Fatalf("expected failure goal update before idle, events=%v", events)
	}
}
