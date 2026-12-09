package daemon

import (
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// Clients read the goal from get_state and attach; the live goal used to be hidden behind an
// unwired hook, so a goal set with /goal never showed up.
func TestGoalStateValueReportsTheLiveGoal(t *testing.T) {
	dir := t.TempDir()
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
