package daemon

import (
	"context"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestQueueWakeRetriesOnlyOwedGoalContinuation(t *testing.T) {
	dir := t.TempDir()
	engine := &AgentSessionEngine{goalContinuation: &GoalContinuationGate{}}
	session := &core.SessionEngine{Session: &core.AgentSession{Session: core.NewSessionManager(dir)}, GoalDriver: core.NewGoalDriver()}
	if seeded, err := session.SeedInitialGoal("finish the task", nil); err != nil || !seeded {
		t.Fatalf("seed goal = %v, %v", seeded, err)
	}
	engine.AdoptHandles(session)
	worker := NewWorker(WorkerConfig{}, engine)
	delivered := 0
	engine.SetWorkerCallbacks(EngineCallbacks{GoalAdmission: func(any) error { delivered++; return nil }})
	worker.wakeQueuedInput()
	if delivered != 0 {
		t.Fatal("wake minted a continuation that was not owed")
	}
	session.ConsultGoalContinuation(core.ContinuationTriggerTurnEnd, core.GoalContinuationBlockers{WorkUnsettled: true})
	worker.wakeQueuedInput()
	worker.wakeQueuedInput()
	if delivered != 1 || session.GoalState().ContinuationsUsed != 1 {
		t.Fatalf("wakes delivered %d continuations, used %d", delivered, session.GoalState().ContinuationsUsed)
	}
}

func TestChildSettlementRetriesOwedGoalContinuation(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir, SupervisorLink: &SupervisorLinkConfig{ActiveSessionID: "parent"}})
	if err != nil {
		t.Fatal(err)
	}
	session := &core.SessionEngine{Session: &core.AgentSession{Session: core.NewSessionManager(dir)}, GoalDriver: core.NewGoalDriver()}
	if seeded, err := session.SeedInitialGoal("finish the task", nil); err != nil || !seeded {
		t.Fatalf("seed goal = %v, %v", seeded, err)
	}
	engine.AdoptHandles(session)
	delivered := make(chan struct{}, 1)
	engine.SetWorkerCallbacks(EngineCallbacks{GoalAdmission: func(any) error { delivered <- struct{}{}; return nil }})
	engine.children.Register(ChildRecord{ChildID: "child", State: RunState{phase: phaseVerdict, result: RunVerdict{Kind: "error"}}})
	minted, err := engine.admitGoalContinuation(context.Background(), core.ContinuationTriggerTurnEnd, engine.refreshGoalContinuationWork())
	if err != nil || minted {
		t.Fatalf("boundary = %v, %v", minted, err)
	}
	if !engine.children.SettleChild("child") {
		t.Fatal("child did not settle")
	}
	select {
	case <-delivered:
	case <-time.After(time.Second):
		t.Fatal("settling child did not retry owed continuation")
	}
}
