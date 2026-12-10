package daemon

import (
	"context"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestOwedGoalMintRollsBackOnSessionClose(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	manager := core.Persisted(dir, dir)
	session := &core.SessionEngine{Session: &core.AgentSession{Session: manager}, GoalDriver: core.NewGoalDriver()}
	if seeded, err := session.SeedInitialGoal("finish the task", nil); err != nil || !seeded {
		t.Fatalf("seed: %v, %v", seeded, err)
	}
	session.ConsultGoalContinuation(core.ContinuationTriggerTurnEnd, core.GoalContinuationBlockers{WorkUnsettled: true})
	engine := &AgentSessionEngine{goalContinuation: &GoalContinuationGate{}}
	engine.AdoptHandles(session)
	delivered := 0
	engine.SetWorkerCallbacks(EngineCallbacks{
		GoalAdmission:      func(any) error { delivered++; return nil },
		GoalAdmissionProbe: func() bool { engine.MarkSessionClosed(); return false },
	})
	minted, err := engine.admitGoalContinuation(context.Background(), core.ContinuationTriggerOwedRetry, core.GoalContinuationBlockers{})
	if err != nil || minted || delivered != 0 {
		t.Fatalf("closed session admitted continuation: minted=%v delivered=%d err=%v", minted, delivered, err)
	}
	if state := session.GoalState(); state.ContinuationsUsed != 0 || session.GoalDriver.PendingContinuation() {
		t.Fatalf("used=%d pending=%v", state.ContinuationsUsed, session.GoalDriver.PendingContinuation())
	}
	if saved := core.LatestPersistedGoalState(core.OpenSession(dir, dir, manager.SessionFile())); saved.ContinuationsUsed != 0 || saved.Status != types.GoalStatusActive {
		t.Fatalf("persisted state: %#v", saved)
	}
	engine.ClearSessionClosed()
	engine.SetWorkerCallbacks(EngineCallbacks{GoalAdmission: func(any) error { delivered++; return nil }})
	if !engine.RetryGoalContinuation() || delivered != 1 {
		t.Fatalf("owed continuation not retried: delivered=%d", delivered)
	}
}
