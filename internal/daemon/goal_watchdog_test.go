package daemon

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestGoalWatchdogDoesNotEmitAfterSessionReplacement(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	manager := core.Persisted(dir, dir)
	session := &core.SessionEngine{Session: &core.AgentSession{Session: manager}, GoalDriver: core.NewGoalDriver()}
	if _, err := session.SeedInitialGoal("finish the task", nil); err != nil {
		t.Fatal(err)
	}
	engine := &AgentSessionEngine{goalContinuation: &GoalContinuationGate{}}
	engine.AdoptHandles(session)
	entered, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	engine.SetWorkerCallbacks(EngineCallbacks{GoalAdmission: func(any) error {
		close(entered)
		<-release
		defer close(returned)
		return errors.New("old watchdog failure")
	}})
	worker := NewWorker(WorkerConfig{}, nil)
	worker.Core.Store = NewSessionFile(t.TempDir(), nil, 0)
	worker.Core.Generation = "old"
	setCreatedForTest(worker)
	oldTick, oldRetry := goalWatchdogTick, goalIdleRetryAfter
	goalWatchdogTick, goalIdleRetryAfter = time.Millisecond, time.Millisecond
	defer func() { goalWatchdogTick, goalIdleRetryAfter = oldTick, oldRetry }()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); worker.runGoalWatchdog(ctx, engine) }()
	defer func() { cancel(); <-done }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("watchdog did not start admission")
	}
	replacement := NewSessionFile(t.TempDir(), nil, 0)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Store, core.Generation = replacement, "new"
	})
	close(release)
	<-returned
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("watchdog did not finish")
	}
	if len(replacement.Entries) != 0 {
		t.Fatalf("old watchdog wrote replacement session: %+v", replacement.Entries)
	}
}

func TestGoalWatchdogReportsPersistenceFailure(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	manager := core.Persisted(dir, dir)
	session := &core.SessionEngine{Session: &core.AgentSession{Session: manager}, GoalDriver: core.NewGoalDriver()}
	if _, err := session.SeedInitialGoal("finish the task", nil); err != nil {
		t.Fatal(err)
	}
	transcripts, err := core.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := transcripts.Database().Exec(`CREATE TRIGGER fail_goal_write BEFORE INSERT ON session_entries BEGIN SELECT RAISE(FAIL, 'test write failure'); END`); err != nil {
		t.Fatal(err)
	}
	engine := &AgentSessionEngine{goalContinuation: &GoalContinuationGate{}}
	engine.AdoptHandles(session)
	engine.SetWorkerCallbacks(EngineCallbacks{GoalAdmission: func(any) error { return nil }})
	w := NewWorker(WorkerConfig{}, nil)
	frames := w.Events.Subscribe()
	oldTick, oldRetry := goalWatchdogTick, goalIdleRetryAfter
	goalWatchdogTick, goalIdleRetryAfter = time.Millisecond, time.Millisecond
	defer func() { goalWatchdogTick, goalIdleRetryAfter = oldTick, oldRetry }()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); w.runGoalWatchdog(ctx, engine) }()
	defer func() { cancel(); <-done }()
	select {
	case frame := <-frames:
		if !strings.Contains(string(frame.Payload), "Goal continuation failed:") {
			t.Fatalf("wrong notice: %s", frame.Payload)
		}
	case <-time.After(time.Second):
		t.Fatal("goal persistence failure was not visible to the user")
	}
}

// An idle session with an active goal used to stay idle forever after a restart or a missed retry.
func TestGoalWatchdogDue(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state goalWatchdogState
		want  bool
	}{
		{"idle goal resumes", goalWatchdogState{goalActive: true, idleFor: goalIdleRetryAfter}, true},
		{"just ended", goalWatchdogState{goalActive: true, idleFor: time.Second}, false},
		{"no goal", goalWatchdogState{idleFor: time.Hour}, false},
		{"busy", goalWatchdogState{goalActive: true, busy: true, idleFor: time.Hour}, false},
		{"input queued", goalWatchdogState{goalActive: true, queued: true, idleFor: time.Hour}, false},
		{"child working, soon", goalWatchdogState{goalActive: true, childBusy: true, idleFor: time.Minute}, false},
		{"child working, first check after start", goalWatchdogState{goalActive: true, childBusy: true, sinceStart: true, idleFor: goalIdleRetryAfter}, true},
		{"child working, long", goalWatchdogState{goalActive: true, childBusy: true, idleFor: goalChildBusyInterval}, true},
	} {
		if got := goalWatchdogDue(tc.state); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestGoalWatchdogDoesNotChargeWhileBashRunning(t *testing.T) {
	engine := &AgentSessionEngine{goalContinuation: &GoalContinuationGate{}}
	session := &core.SessionEngine{Session: &core.AgentSession{Session: core.InMemory(t.TempDir())}, GoalDriver: core.NewGoalDriver()}
	if _, err := session.SeedInitialGoal("work", nil); err != nil {
		t.Fatal(err)
	}
	engine.AdoptHandles(session)
	engine.LiveHandles().BackgroundBashProbe = func() int { return 1 }
	engine.SetWorkerCallbacks(EngineCallbacks{GoalAdmission: func(any) error { t.Error("unexpected continuation"); return nil }})
	worker := NewWorker(WorkerConfig{}, nil)
	worker.Core.Store = NewSessionFile(t.TempDir(), nil, 0)
	setCreatedForTest(worker)
	oldTick, oldRetry := goalWatchdogTick, goalIdleRetryAfter
	goalWatchdogTick, goalIdleRetryAfter = time.Millisecond, time.Millisecond
	defer func() { goalWatchdogTick, goalIdleRetryAfter = oldTick, oldRetry }()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	worker.runGoalWatchdog(ctx, engine)
	if used := session.GoalState().ContinuationsUsed; used != 0 || !session.GoalDriver.OwesContinuation() {
		t.Fatalf("watchdog must defer, not charge a blocked goal: used=%d", used)
	}
}
