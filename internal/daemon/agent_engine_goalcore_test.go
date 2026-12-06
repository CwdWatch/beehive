package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestQueuedGoalInputWaitsForNextBoundaryWithoutOwingContinuation(t *testing.T) {
	session := &core.SessionEngine{
		Session:    &core.AgentSession{Session: core.NewSessionManager(t.TempDir())},
		GoalDriver: core.NewGoalDriver(),
	}
	if seeded, err := session.SeedInitialGoal("finish the task", nil); err != nil || !seeded {
		t.Fatalf("seed goal = %v, %v", seeded, err)
	}
	engine := &AgentSessionEngine{goalContinuation: &GoalContinuationGate{}}
	engine.AdoptHandles(session)
	queued, delivered := true, 0
	engine.SetWorkerCallbacks(EngineCallbacks{
		GoalAdmissionProbe: func() bool { return queued },
		GoalAdmission:      func(any) { delivered++ },
	})
	boundary := func() bool {
		t.Helper()
		minted, err := engine.admitGoalContinuation(context.Background(), core.ContinuationTriggerTurnEnd, engine.refreshGoalContinuationWork())
		if err != nil {
			t.Fatal(err)
		}
		return minted
	}
	if boundary() || delivered != 0 || session.GoalState().ContinuationsUsed != 0 {
		t.Fatal("queued user input did not hold the natural boundary")
	}
	queued = false
	if engine.RetryGoalContinuation() || delivered != 0 || session.GoalState().ContinuationsUsed != 0 {
		t.Fatal("queued input was treated as owed asynchronous work")
	}
	if !boundary() || delivered != 1 || session.GoalState().ContinuationsUsed != 1 {
		t.Fatal("the next natural boundary did not admit one continuation")
	}
}

func TestLateQueuedGoalInputRollsBackMint(t *testing.T) {
	for _, tc := range []struct {
		name    string
		wasOwed bool
		trigger core.ContinuationTrigger
	}{
		{name: "natural", trigger: core.ContinuationTriggerTurnEnd},
		{name: "natural consumes owed", wasOwed: true, trigger: core.ContinuationTriggerTurnEnd},
		{name: "owed retry", wasOwed: true, trigger: core.ContinuationTriggerOwedRetry},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			manager := core.Persisted(dir, dir)
			session := &core.SessionEngine{Session: &core.AgentSession{Session: manager}, GoalDriver: core.NewGoalDriver()}
			if seeded, err := session.SeedInitialGoal("finish the task", nil); err != nil || !seeded {
				t.Fatalf("seed goal = %v, %v", seeded, err)
			}
			if tc.wasOwed {
				session.ConsultGoalContinuation(core.ContinuationTriggerTurnEnd, core.GoalContinuationBlockers{WorkUnsettled: true})
			}
			engine := &AgentSessionEngine{goalContinuation: &GoalContinuationGate{}}
			engine.AdoptHandles(session)
			probes, delivered := 0, 0
			engine.SetWorkerCallbacks(EngineCallbacks{
				GoalAdmissionProbe: func() bool { probes++; return probes == 2 },
				GoalAdmission:      func(any) { delivered++ },
			})
			minted, err := engine.admitGoalContinuation(context.Background(), tc.trigger, engine.refreshGoalContinuationWork())
			if err != nil || minted || delivered != 0 {
				t.Errorf("late input admitted work: minted=%v, delivered=%d, err=%v", minted, delivered, err)
			}
			if state := session.GoalState(); state.ContinuationsUsed != 0 || session.GoalDriver.PendingContinuation() {
				t.Errorf("late input spent a slot or left a guard: used=%d, pending=%v", state.ContinuationsUsed, session.GoalDriver.PendingContinuation())
			}
			if saved := core.LatestPersistedGoalState(core.OpenSession(dir, dir, manager.SessionFile())); saved.ContinuationsUsed != 0 || saved.Status != types.GoalStatusActive {
				t.Errorf("rollback was not persisted: used=%d, status=%s", saved.ContinuationsUsed, saved.Status)
			}
			if engine.RetryGoalContinuation() != tc.wasOwed || (delivered == 1) != tc.wasOwed {
				t.Errorf("rollback did not preserve owed=%v: delivered=%d", tc.wasOwed, delivered)
			}
		})
	}
}

func TestBuiltHandlesGoalPublicationIgnoresElapsedAge(t *testing.T) {
	id := "goal-1"
	goal := types.GoalState{Status: types.GoalStatusActive, GoalID: &id, TimeUsedSeconds: 3}
	handles := &BuiltHandles{}
	if handles.publishGoal(&goal) == nil {
		t.Fatal("initial goal should publish")
	}
	goal.TimeUsedSeconds = 4
	if handles.publishGoal(&goal) != nil {
		t.Fatal("elapsed age alone should not republish")
	}
	goal.TokensUsed = 1
	if handles.publishGoal(&goal) == nil {
		t.Fatal("semantic goal change should publish")
	}
}

func TestGoalWakeScheduleUsesMillisecondTimestamp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	if err := os.WriteFile(path, []byte(`{"type":"session","id":"session-1","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/tmp"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	store := core.NewAgentCronJobStore(filepath.Join(dir, "jobs.json"))
	engine := &AgentSessionEngine{
		config:    AgentEngineConfig{SupervisorLink: &SupervisorLinkConfig{ActiveSessionID: "active-1"}, CronStore: &KernelCronWiring{Store: store}},
		lifecycle: NewEngineLifecycle(dir),
	}
	engine.SetSessionFile(&path)
	at := uint64(time.Now().Add(time.Hour).UnixMilli() / 1000 * 1000)
	if _, ok := engine.armOneShotWakeJob(at, "goal_backoff_wake", "wake", "wake"); !ok {
		t.Fatal("failed to arm wake")
	}
	jobs, err := store.List()
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs = %#v, err = %v", jobs, err)
	}
	if want := "at " + ISOFromUnixMS(at); jobs[0].Schedule.Expression != want {
		t.Fatalf("schedule = %q, want %q", jobs[0].Schedule.Expression, want)
	}
}
