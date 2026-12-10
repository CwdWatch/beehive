package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"testing"
	"time"
	"weak"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func (e *AgentSessionEngine) admitGoalContinuation(ctx context.Context, trigger core.ContinuationTrigger, blockers core.GoalContinuationBlockers) (bool, error) {
	return e.admitGoalContinuationWith(ctx, trigger, blockers, e.captureGoalAdmission())
}

func TestProgressNotesDoNotWaitForSessionBuildLock(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	notes := &core.RlmProgressNotes{}
	notes.Note("working", 1)
	engine := &AgentSessionEngine{}
	engine.AdoptHandles(&core.SessionEngine{RlmProgressNotes: notes})
	for _, operation := range []struct {
		name string
		run  func()
	}{
		{"read", func() { engine.ProgressNote() }},
		{"clear", engine.ClearProgressNote},
	} {
		t.Run(operation.name, func(t *testing.T) {
			engine.buildMu.Lock()
			done := make(chan struct{})
			go func() { operation.run(); close(done) }()
			blocked := false
			select {
			case <-done:
			case <-time.After(200 * time.Millisecond):
				blocked = true
			}
			engine.buildMu.Unlock()
			<-done
			if blocked {
				t.Fatal("progress note operation waited for buildMu, which can deadlock with goal queue purge")
			}
		})
	}
	if notes.LatestNote() != nil {
		t.Fatal("clear did not clear the published progress note")
	}
}

func TestGoalAdmissionFailureRollsBackMint(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	manager := core.Persisted(dir, dir)
	session := &core.SessionEngine{Session: &core.AgentSession{Session: manager}, GoalDriver: core.NewGoalDriver()}
	if seeded, err := session.SeedInitialGoal("finish the task", nil); err != nil || !seeded {
		t.Fatalf("seed goal: %v, %v", seeded, err)
	}
	engine := &AgentSessionEngine{goalContinuation: &GoalContinuationGate{}}
	engine.AdoptHandles(session)
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
	mailbox, err := openTestMailbox(filepath.Join(dir, "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	worker.mailbox = mailbox
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	WireAgentEngine(engine, worker.workerEngineWiring(engine))
	minted, admissionErr := engine.admitGoalContinuation(context.Background(), core.ContinuationTriggerTurnEnd, engine.refreshGoalContinuationWork())
	if admissionErr == nil || minted {
		t.Fatalf("failed admission: minted=%v, error=%v", minted, admissionErr)
	}
	if state := session.GoalState(); state.ContinuationsUsed != 0 || session.GoalDriver.PendingContinuation() {
		t.Fatalf("failed admission spent goal budget: %+v (admission error: %v)", state, admissionErr)
	}
	if saved := core.LatestPersistedGoalState(core.OpenSession(dir, dir, manager.SessionFile())); saved.ContinuationsUsed != 0 {
		t.Fatalf("rollback not persisted: %+v", saved)
	}
	runtime.KeepAlive(worker)
}

func TestGoalAdmissionUnavailableWorkerRollsBackMint(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	manager := core.Persisted(dir, dir)
	session := &core.SessionEngine{Session: &core.AgentSession{Session: manager}, GoalDriver: core.NewGoalDriver()}
	if seeded, err := session.SeedInitialGoal("finish the task", nil); err != nil || !seeded {
		t.Fatalf("seed goal: %v, %v", seeded, err)
	}
	engine := &AgentSessionEngine{goalContinuation: &GoalContinuationGate{}}
	engine.AdoptHandles(session)
	continuation, err := engine.mintGoalContinuation(context.Background(), core.ContinuationTriggerTurnEnd, core.GoalContinuationBlockers{})
	if err != nil || continuation == nil {
		t.Fatalf("mint: %v, %v", continuation, err)
	}
	callback := workerGoalAdmission(weak.Pointer[Worker]{}, weak.Make(engine), 0)
	work := GoalTurnEndWork{Request: continuation.Request, PendingHandle: continuation.PendingHandle, Rollback: continuation.Rollback, DeferRollback: continuation.DeferRollback}
	if err := callback(work); err == nil {
		t.Fatal("expected unavailable worker error")
	}
	if state := session.GoalState(); state.ContinuationsUsed != 0 || session.GoalDriver.PendingContinuation() {
		t.Fatalf("failed admission spent goal budget: %+v", state)
	}
	if saved := core.LatestPersistedGoalState(core.OpenSession(dir, dir, manager.SessionFile())); saved.ContinuationsUsed != 0 {
		t.Fatalf("rollback not persisted: %+v", saved)
	}
	runtime.KeepAlive(engine)
}

func TestRejectedGoalMintRollsBackAtSettlementAndRetirement(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	for _, tc := range []struct {
		name string
		fail bool
		held bool
	}{{"replacement", false, false}, {"failed replacement", true, false}, {"held at replacement", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			manager := core.Persisted(dir, dir)
			session := &core.SessionEngine{Session: &core.AgentSession{Session: manager}, GoalDriver: core.NewGoalDriver()}
			if seeded, err := session.SeedInitialGoal("finish the task", nil); err != nil || !seeded {
				t.Fatalf("seed goal: %v, %v", seeded, err)
			}
			engine := &AgentSessionEngine{goalContinuation: &GoalContinuationGate{}}
			engine.AdoptHandles(session)
			worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
			WireAgentEngine(engine, worker.workerEngineWiring(engine))
			callback := engine.WorkerCallbacks().GoalAdmission
			continuation, err := engine.mintGoalContinuation(context.Background(), core.ContinuationTriggerTurnEnd, core.GoalContinuationBlockers{})
			if err != nil || continuation == nil {
				t.Fatalf("mint: %v, %v", continuation, err)
			}
			work := GoalTurnEndWork{Request: continuation.Request, PendingHandle: continuation.PendingHandle, Rollback: continuation.Rollback, DeferRollback: continuation.DeferRollback}
			if tc.held {
				engine.goalContinuation.UpdateWork(false, 1, 0)
				if delivered, err := engine.goalContinuation.Deliver(work); err != nil || delivered {
					t.Fatalf("hold: %v %v", delivered, err)
				}
			}
			state := &sessionReplacementState{generation: worker.replacementGeneration.Add(1), done: make(chan struct{})}
			worker.replacement.Store(state)
			if !tc.held {
				if err := callback(work); !errors.Is(err, errEngineSessionReplaced) {
					t.Fatalf("admission: %v", err)
				}
			}
			if got := session.GoalState().ContinuationsUsed; got != 1 {
				t.Fatalf("rollback ran before settlement: %d", got)
			}
			ctx := context.Background()
			if tc.fail {
				worker.mutateCoreForTest(t, func(session *SessionCore) {
					session.Busy = true
				})
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			err = worker.TeardownForReplacement(ctx)
			if tc.fail {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("teardown = %v", err)
				}
				// The old turn's settlement flushes after a canceled replacement.
				if err := session.FlushDeferredGoalRollbacks(); err != nil {
					t.Fatal(err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if state := session.GoalState(); state.ContinuationsUsed != 0 || session.GoalDriver.PendingContinuation() {
				t.Fatalf("rejected mint spent goal budget: %+v", state)
			}
			if saved := core.LatestPersistedGoalState(core.OpenSession(dir, dir, manager.SessionFile())); saved.ContinuationsUsed != 0 {
				t.Fatalf("rollback not persisted: %+v", saved)
			}
			worker.replacement.Store(nil)
			close(state.done)
		})
	}
}

func TestQueuedGoalInputWaitsForNextBoundaryWithoutOwingContinuation(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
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
		GoalAdmission:      func(any) error { delivered++; return nil },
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
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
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
				GoalAdmission:      func(any) error { delivered++; return nil },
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
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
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

func TestRefusedGoalMintSchedulesBackoffWake(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	for _, tc := range []struct {
		name    string
		trigger core.ContinuationTrigger
	}{
		{"natural", core.ContinuationTriggerTurnEnd},
		{"owed", core.ContinuationTriggerOwedRetry},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			manager := core.Persisted(dir, dir)
			loop := agent.NewAgent(agent.AgentOptions{})
			session := &core.SessionEngine{Session: core.NewAgentSession(loop, manager, nil), GoalDriver: core.NewGoalDriver()}
			seeded, err := session.SeedInitialGoal("finish the task", nil)
			if err != nil || !seeded {
				t.Fatalf("seed goal = %v, %v", seeded, err)
			}
			loop.SetMessages([]agent.AgentMessage{{Role: "assistant", Assistant: &agent.AssistantMessage{StopReason: agent.StopReasonStop, Timestamp: int64(core.NowMillis()) + 1}}})
			store := core.NewAgentCronJobStore(filepath.Join(dir, "jobs.json"))
			engine := &AgentSessionEngine{
				config:                 AgentEngineConfig{SupervisorLink: &SupervisorLinkConfig{ActiveSessionID: "active-1"}, CronStore: &KernelCronWiring{Store: store}},
				lifecycle:              NewEngineLifecycle(dir),
				autonomousContinuation: &AutonomousContinuationGate{},
			}
			engine.AdoptHandles(session)
			path := manager.SessionFile()
			engine.SetSessionFile(&path)
			if tc.trigger == core.ContinuationTriggerOwedRetry {
				session.ConsultGoalContinuation(core.ContinuationTriggerTurnEnd, core.GoalContinuationBlockers{WorkUnsettled: true})
			}
			if row, err := engine.mintGoalContinuation(context.Background(), tc.trigger, core.GoalContinuationBlockers{}); row != nil || err != nil {
				t.Fatalf("empty turn minted a continuation: %v, %v", row, err)
			}
			wake := session.GoalBackoffWakeAt()
			jobs, err := store.List()
			if wake == nil || err != nil || len(jobs) != 1 || jobs[0].Schedule.Expression != "at "+ISOFromUnixMS(*wake) || jobs[0].Prompt != core.GoalBackoffWakeMarkerText {
				t.Fatalf("no scheduled backoff retry: wake=%v, jobs=%+v, err=%v", wake, jobs, err)
			}
			loop.SetMessages([]agent.AgentMessage{{Role: "assistant", Assistant: &agent.AssistantMessage{
				StopReason: agent.StopReasonStop, Timestamp: int64(*wake),
				Content: []agent.AssistantContent{{Text: &agent.TextContent{Text: "made progress"}}, {ToolCall: &agent.ToolCall{ID: "call-1", Name: "python_repl"}}},
			}}})
			if row, err := engine.mintGoalContinuation(context.Background(), tc.trigger, core.GoalContinuationBlockers{}); row == nil || err != nil {
				t.Fatalf("productive turn did not mint: %v, %v", row, err)
			}
			jobs, err = store.List()
			if err != nil || len(jobs) != 1 || jobs[0].Status == core.JobStatusActive {
				t.Fatalf("successful mint left the old wake active: jobs=%+v, err=%v", jobs, err)
			}
		})
	}
}

func TestGoalWakeScheduleUsesMillisecondTimestamp(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Create(context.Background(), "session", `{"type":"session","id":"session-1","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/tmp"}`); err != nil {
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

func TestHeldGoalKeepsOriginatingAdmission(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	gate := &GoalContinuationGate{}
	gate.SetCallbacks(func(GoalTurnEndWork) error { return errEngineSessionReplaced }, nil)
	gate.UpdateWork(true, 0, 0)
	if _, err := gate.Deliver(GoalTurnEndWork{Text: "old"}); err != nil {
		t.Fatal(err)
	}
	called := false
	gate.SetCallbacks(func(GoalTurnEndWork) error { called = true; return nil }, nil)
	gate.UpdateWork(false, 0, 0)
	_, err := gate.RetryHeld()
	if err != errEngineSessionReplaced || called {
		t.Fatalf("held old goal reached replacement callback: err=%v called=%v", err, called)
	}
}
