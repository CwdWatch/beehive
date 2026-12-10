package core

import (
	"errors"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestGoalContinuationPersistenceFailureReturnsErrorDecision(t *testing.T) {
	manager := NewSessionManager(t.TempDir())
	engine := &SessionEngine{Session: &AgentSession{Session: manager}, GoalDriver: NewGoalDriver()}
	if _, err := engine.GoalDriver.Start(manager, "work", nil); err != nil {
		t.Fatal(err)
	}
	path := t.TempDir()
	manager.persist = true
	manager.flushed = true
	manager.sessionFile = &path
	decision := engine.ConsultGoalContinuation(ContinuationTriggerTurnEnd, GoalContinuationBlockers{})
	if decision.Kind != "error" {
		t.Fatalf("persistence failure was hidden: %+v", decision)
	}
}

func TestGoalReloadSameTimelinePreservesInMemoryBudgetAndContinuation(t *testing.T) {
	manager := NewSessionManager(t.TempDir())
	driver := NewGoalDriver()
	if _, err := driver.Start(manager, "finish the task", nil); err != nil {
		t.Fatal(err)
	}
	driver.state.TokensUsed = 42
	driver.state.ContinuationsUsed = 3
	driver.pendingContinuation.Store(true)
	driver.ReloadFromBranch(manager, GoalBranchReloadSameTimeline)
	if driver.state.TokensUsed != 42 || driver.state.ContinuationsUsed != 3 || !driver.PendingContinuation() {
		t.Fatalf("same-timeline reload lost in-memory accounting or pending continuation: %#v pending=%t", driver.state, driver.PendingContinuation())
	}
}

func TestGoalBoundarySeedsThenAccountsBudget(t *testing.T) {
	manager := NewSessionManager(t.TempDir())
	session := &AgentSession{Session: manager, PendingNextTurnRows: &CustomMessageMailbox{}}
	budget := uint64(1)
	engine := &SessionEngine{Session: session, GoalDriver: NewGoalDriver()}

	seeded, err := engine.SeedInitialGoal("finish the task", &budget)
	if err != nil || !seeded {
		t.Fatalf("seed initial goal: seeded=%t err=%v", seeded, err)
	}
	rows := session.TakeNextTurnRows()
	if len(rows) != 1 || rows[0].RoleName() != "custom" {
		t.Fatalf("goal seed should queue one custom continuation row, got %#v", rows)
	}
	converted, ok := CustomMessageToLoopRow(GoalContextMessage(engine.GoalState(), GoalContextContinuation))
	if !ok || converted.RoleName() != "custom" {
		t.Fatalf("custom goal row should convert into the agent wire shape: %#v", converted)
	}

	outcome, err := engine.RecordGoalUsage("assistant-turn", types.Usage{Input: 1})
	if err != nil || outcome != UsageOutcomeBudgetReached {
		t.Fatalf("account budget: outcome=%v err=%v", outcome, err)
	}
	if state := engine.GoalState(); state.Status != types.GoalStatusBudgetLimited {
		t.Fatalf("budget crossing should limit the goal, got %q", state.Status)
	}
	if steer := engine.GoalBudgetLimitSteer(); steer == nil || steer.CustomType != GoalContextCustomType {
		t.Fatalf("budget-limited goal should produce its wrap-up context, got %#v", steer)
	}
}

func TestFailGoalForTerminalErrorPreservesProviderFailureKind(t *testing.T) {
	for _, test := range []struct {
		kind        string
		wantBackoff bool
	}{{kind: "safety"}, {kind: "transport", wantBackoff: true}} {
		manager := NewSessionManager(t.TempDir())
		engine := &SessionEngine{Session: &AgentSession{Session: manager}, GoalDriver: NewGoalDriver()}
		if seeded, err := engine.SeedInitialGoal("finish the task", nil); err != nil || !seeded {
			t.Fatalf("seed active goal: seeded=%t err=%v", seeded, err)
		}
		failure := "provider failure"
		if err := engine.FailGoalForTerminalError(&failure, &test.kind); err != nil {
			t.Fatal(err)
		}
		if got := engine.GoalBackoffWakeAt() != nil; got != test.wantBackoff {
			t.Errorf("failure kind %q backoff=%t; want %t", test.kind, got, test.wantBackoff)
		}
	}
}

func TestSeedInitialGoalDoesNotOverwriteNonBootstrapBranch(t *testing.T) {
	manager := NewSessionManager(t.TempDir())
	if _, err := manager.AppendCustomEntry("existing-row", nil); err != nil {
		t.Fatal(err)
	}
	engine := &SessionEngine{
		Session:    &AgentSession{Session: manager, PendingNextTurnRows: &CustomMessageMailbox{}},
		GoalDriver: NewGoalDriver(),
	}
	seeded, err := engine.SeedInitialGoal("finish the task", nil)
	if err != nil || seeded {
		t.Fatalf("non-bootstrap branch must reject goal seeding: seeded=%t err=%v", seeded, err)
	}
	if state := engine.GoalState(); state.Status != types.GoalStatusIdle {
		t.Fatalf("rejected seed must leave the goal idle, got %q", state.Status)
	}
}

func TestGoalUpdateDoesNotMutateWhenWithdrawalFails(t *testing.T) {
	manager := NewSessionManager(t.TempDir())
	failure := errors.New("withdrawal failed")
	engine := &SessionEngine{Session: &AgentSession{Session: manager}, GoalDriver: NewGoalDriver(), QueuedGoalContextPurge: func() error { return failure }}
	if _, err := engine.GoalDriver.Start(manager, "old objective", nil); err != nil {
		t.Fatal(err)
	}
	objective := "new objective"
	if _, _, err := engine.ControlGoal("update", &objective, nil); !errors.Is(err, failure) {
		t.Fatalf("unexpected error: %v", err)
	}
	if state := engine.GoalState(); state.Objective == nil || *state.Objective != "old objective" {
		t.Fatalf("goal changed after failed withdrawal: %+v", state)
	}
}

func TestGoalUpdateWithdrawsQueuedContext(t *testing.T) {
	manager := NewSessionManager(t.TempDir())
	purged := false
	engine := &SessionEngine{Session: &AgentSession{Session: manager}, GoalDriver: NewGoalDriver(), QueuedGoalContextPurge: func() error { purged = true; return nil }}
	if _, err := engine.GoalDriver.Start(manager, "old objective", nil); err != nil {
		t.Fatal(err)
	}
	engine.GoalDriver.pendingContinuation.Store(true)
	objective := "new objective"
	state, next, err := engine.ControlGoal("update", &objective, nil)
	if err != nil || state.Objective == nil || *state.Objective != objective || next == nil {
		t.Fatalf("update: state=%+v next=%v err=%v", state, next, err)
	}
	if !purged || engine.GoalDriver.PendingContinuation() {
		t.Fatal("stale goal context or its continuation guard was not withdrawn")
	}
}

func TestTryGoalStateDoesNotWaitForMutation(t *testing.T) {
	engine := &SessionEngine{GoalDriver: NewGoalDriver()}
	state, ok := engine.TryGoalState()
	if !ok || state.Status != types.GoalStatusIdle {
		t.Fatalf("uncontended goal snapshot: state=%q ok=%t", state.Status, ok)
	}

	engine.goalMu.Lock()
	_, ok = engine.TryGoalState()
	engine.goalMu.Unlock()
	if ok {
		t.Fatal("goal snapshot waited for an active mutation")
	}
}

func TestFailGoalForTerminalErrorPreservesArmedBackoff(t *testing.T) {
	manager := NewSessionManager(t.TempDir())
	engine := &SessionEngine{Session: &AgentSession{Session: manager}, GoalDriver: NewGoalDriver()}
	if seeded, err := engine.SeedInitialGoal("finish the task", nil); err != nil || !seeded {
		t.Fatalf("seed active goal: seeded=%t err=%v", seeded, err)
	}
	previousError := "previous provider failure"
	engine.GoalDriver.state.LastError = &previousError
	deadline := ^uint64(0)
	engine.GoalDriver.noProgressBackoffUntilMS = deadline
	failure, kind := "provider failure", "transport"
	if err := engine.FailGoalForTerminalError(&failure, &kind); err != nil {
		t.Fatal(err)
	}
	if got := engine.GoalBackoffWakeAt(); got == nil || *got != deadline {
		t.Fatalf("existing backoff deadline = %v, want %d", got, deadline)
	}
}

func TestFailGoalForTerminalErrorClearsBackoffForClassifiedRefusal(t *testing.T) {
	manager := NewSessionManager(t.TempDir())
	engine := &SessionEngine{Session: &AgentSession{Session: manager}, GoalDriver: NewGoalDriver()}
	if seeded, err := engine.SeedInitialGoal("finish the task", nil); err != nil || !seeded {
		t.Fatalf("seed active goal: seeded=%t err=%v", seeded, err)
	}
	failure := "Model refused to respond"
	if err := engine.FailGoalForTerminalError(&failure, nil); err != nil {
		t.Fatal(err)
	}
	if got := engine.GoalBackoffWakeAt(); got != nil {
		t.Fatalf("refusal message armed backoff at %d", *got)
	}
}

func TestPublishedGoalStateDoesNotWaitAndIsIndependent(t *testing.T) {
	manager := NewSessionManager(t.TempDir())
	driver := NewGoalDriver()
	if _, err := driver.Start(manager, "work", nil); err != nil {
		t.Fatal(err)
	}
	engine := &SessionEngine{GoalDriver: driver}
	engine.goalMu.Lock()
	held := engine.GoalDriver.PublishedState()
	engine.goalMu.Unlock()
	*held.Objective = "changed by reader"
	if got := driver.PublishedState(); *got.Objective != "work" {
		t.Fatalf("reader mutated published goal: %+v", got)
	}
	if err := driver.Pause(manager, "paused"); err != nil {
		t.Fatal(err)
	}
	if got := driver.PublishedState(); got.Status != types.GoalStatusPaused {
		t.Fatalf("status: %s", got.Status)
	}
	if _, err := driver.Resume(manager); err != nil {
		t.Fatal(err)
	}
	if got := driver.PublishedState(); got.Status != types.GoalStatusActive {
		t.Fatalf("resumed: %+v", got)
	}
	objective := "updated"
	if _, err := driver.Update(manager, &objective, nil); err != nil {
		t.Fatal(err)
	}
	if got := driver.PublishedState(); got.Objective == nil || *got.Objective != objective {
		t.Fatalf("updated: %+v", got)
	}
	if _, err := driver.RecordAssistantUsage(manager, "row", types.Usage{Input: 2}); err != nil {
		t.Fatal(err)
	}
	if got := driver.PublishedState(); got.TokensUsed != 2 {
		t.Fatalf("usage: %+v", got)
	}
	if err := driver.Complete(manager); err != nil {
		t.Fatal(err)
	}
	if got := driver.PublishedState(); got.Status != types.GoalStatusComplete {
		t.Fatalf("completed: %+v", got)
	}
	if err := driver.Clear(manager); err != nil {
		t.Fatal(err)
	}
	if got := driver.PublishedState(); got.Status != types.GoalStatusIdle {
		t.Fatalf("cleared: %+v", got)
	}
}
