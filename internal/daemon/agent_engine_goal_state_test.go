package daemon

import (
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// Clients read the goal from get_state and attach; the live goal used to be hidden behind an
// unwired hook, so a goal set with /goal never showed up.
func TestGoalStateValueReportsTheLiveGoal(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	session := &core.SessionEngine{Session: core.NewAgentSession(agent.NewAgent(agent.AgentOptions{}), core.Persisted(dir, dir), nil), GoalDriver: core.NewGoalDriver()}
	if seeded, err := session.SeedInitialGoal("ship it", nil); err != nil || !seeded {
		t.Fatalf("seed goal = %v, %v", seeded, err)
	}
	engine := &AgentSessionEngine{lifecycle: NewEngineLifecycle(dir), autonomousContinuation: &AutonomousContinuationGate{}}
	engine.AdoptHandles(session)
	goal, ok := engine.GoalStateValue().(types.GoalState)
	if !ok || goal.Status != types.GoalStatusActive || goal.Objective == nil || *goal.Objective != "ship it" {
		t.Fatalf("goal = %#v", engine.GoalStateValue())
	}
}

func TestGoalStateValueDoesNotWaitForEngineLock(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	session := &core.SessionEngine{Session: core.NewAgentSession(agent.NewAgent(agent.AgentOptions{}), core.Persisted(dir, dir), nil), GoalDriver: core.NewGoalDriver()}
	if _, err := session.GoalDriver.Start(session.Session.Session, "work", nil); err != nil {
		t.Fatal(err)
	}
	engine := &AgentSessionEngine{lifecycle: NewEngineLifecycle(dir), autonomousContinuation: &AutonomousContinuationGate{}}
	engine.AdoptHandles(session)
	engine.stateMu.Lock()
	done := make(chan types.GoalState, 1)
	go func() { done <- engine.GoalStateValue().(types.GoalState) }()
	select {
	case state := <-done:
		if state.Status != types.GoalStatusActive {
			engine.stateMu.Unlock()
			t.Fatal(state)
		}
	case <-time.After(5 * time.Second):
		engine.stateMu.Unlock()
		t.Fatal("goal reader blocked on engine lock")
	}
	engine.stateMu.Unlock()
	engine.MarkSessionClosed()
	if engine.CurrentGoalState() != nil {
		t.Fatal("closed engine exposed its goal")
	}
	engine.ClearSessionClosed()
	if state := engine.CurrentGoalState(); state == nil || state.Status != types.GoalStatusActive {
		t.Fatalf("reopened goal: %+v", state)
	}
}
