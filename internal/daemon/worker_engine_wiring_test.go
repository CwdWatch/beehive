package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestGoalAdmissionProbeDoesNotWaitForSessionLoop(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	worker := NewWorker(WorkerConfig{}, nil)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.setQueue(LaneSteering, []QueuedItem{{Message: "queued"}})
	})
	probe := worker.workerEngineWiring(nil).GoalAdmissionProbe
	done := make(chan bool, 1)
	release := worker.holdSessionLoopForTest(t)
	go func() { done <- probe() }()
	var early, got bool
	select {
	case got = <-done:
		early = true
	case <-time.After(2 * time.Second):
	}
	release()
	if !early {
		<-done
		t.Fatal("goal probe waited for session loop")
	}
	if !got {
		t.Fatal("goal probe missed queued work")
	}
}

func TestEngineWorkerEventWaitsForSessionLoop(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	worker := NewWorker(WorkerConfig{}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	loop := newSessionLoop(ctx, worker.Core)
	worker.sessionMu.Lock()
	worker.sessionLoop, worker.sessionRefs = loop, 1
	worker.sessionMu.Unlock()
	entered, unblock := make(chan struct{}), make(chan struct{})
	barrier := make(chan error, 1)
	go func() {
		barrier <- loop.Do(context.Background(), func(*SessionCore) error { close(entered); <-unblock; return nil })
	}()
	<-entered
	done := make(chan struct{})
	go func() { worker.emitEngineWorkerEvent(map[string]any{"type": "test"}); close(done) }()
	var early bool
	select {
	case <-done:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	if !early {
		<-done
	}
	cancel()
	<-loop.stopped
	if early {
		t.Fatal("engine event bypassed session loop")
	}
}

func TestOldModelUsageCannotWriteNoSessionReplacement(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	worker := NewWorker(WorkerConfig{}, nil)
	callback := worker.workerEngineWiring(nil).PersistModelUsage
	replacement := NewSessionFile(t.TempDir(), nil, 0)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Store = replacement
	})
	worker.replacementGeneration.Add(1)
	err := callback("old", core.ModelUsage{})
	if !errors.Is(err, errEngineSessionReplaced) || len(replacement.Entries) != 0 {
		t.Fatalf("old usage entered replacement: error=%v rows=%d", err, len(replacement.Entries))
	}
}

func TestGoalQueuePurgeKeepsDurableWithdrawalOnCheckpointFailure(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session", RecoveryJournalPath: filepath.Join(dir, "recovery")}, nil)
	journal, err := worker.recoveryJournalLocked()
	if err != nil {
		t.Fatal(err)
	}
	defer worker.closeRecoveryJournal()
	journal.home = filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(journal.home, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	mailbox, err := openTestMailbox(filepath.Join(dir, "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	worker.mailbox = mailbox
	custom := json.RawMessage(`{"role":"custom","customType":"goal_context","content":"continue"}`)
	if err := worker.AdmitGoalFollowUp(GoalTurnEndWork{Request: PromptRequest{CustomMessage: custom}}); err != nil {
		t.Fatal(err)
	}
	id := worker.Core.followUpItems()[0].InputID
	engine := &AgentSessionEngine{}
	if err := worker.workerEngineWiring(engine).GoalQueuePurge(); err == nil {
		t.Fatal("checkpoint error was swallowed")
	}
	if len(worker.Core.followUpItems()) != 0 || !mailbox.Withdrawn(id) {
		t.Fatal("durably withdrawn goal remained queued")
	}
}

func TestAutonomousPurgeWithdrawsMailboxInput(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	worker := NewWorker(WorkerConfig{}, nil)
	mailbox, err := openTestMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	worker.mailbox = mailbox
	if err := worker.AdmitAutonomousFollowUp("continue"); err != nil {
		t.Fatal(err)
	}
	id := worker.Core.followUpItems()[0].InputID
	engine := &AgentSessionEngine{}
	if err := worker.workerEngineWiring(engine).AutonomousQueuePurge(); err != nil {
		t.Fatal(err)
	}
	if len(worker.Core.followUpItems()) != 0 || !mailbox.Withdrawn(id) {
		t.Fatal("autonomous withdrawal was not persisted")
	}
}

func TestAutonomousPurgeRefusesFailedMailbox(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	worker := NewWorker(WorkerConfig{}, nil)
	mailbox, err := openTestMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	worker.mailbox = mailbox
	if err := worker.AdmitAutonomousFollowUp("continue"); err != nil {
		t.Fatal(err)
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	engine := &AgentSessionEngine{}
	if err := worker.workerEngineWiring(engine).AutonomousQueuePurge(); err == nil {
		t.Fatal("mailbox failure was swallowed")
	}
	if len(worker.Core.followUpItems()) != 1 {
		t.Fatal("autonomous continuation removed after failed withdrawal")
	}
}

func TestGoalQueuePurgeRefusesFailedMailbox(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	mailbox, err := openTestMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	worker.mailbox = mailbox
	custom := json.RawMessage(`{"role":"custom","customType":"goal_context","content":"continue"}`)
	if err := worker.AdmitGoalFollowUp(GoalTurnEndWork{Request: PromptRequest{CustomMessage: custom}}); err != nil {
		t.Fatal(err)
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	engine := &AgentSessionEngine{}
	worker.workerEngineWiring(engine).GoalQueuePurge()
	if len(worker.Core.followUpItems()) != 1 {
		t.Fatal("goal was removed after mailbox withdrawal failed")
	}
}

func TestWorkerModelUsageUsesDurableSessionWriter(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "session.jsonl")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{AgentDir: dir}, nil)
	worker.Core.Store = store
	engine := &AgentSessionEngine{}
	WireAgentEngine(engine, worker.workerEngineWiring(engine))
	persist := engine.WorkerCallbacks().PersistModelUsage
	if persist == nil {
		t.Fatal("worker did not provide a durable model usage sink")
	}
	sink := &workerModelUsageStore{RlmChildUsageStore: core.NewSessionUsageStore(core.InMemory(dir)), persist: persist}
	var billed []core.BilledRow
	if err := sink.ObserveBilledRows(context.Background(), func(row core.BilledRow) { billed = append(billed, row) }); err != nil {
		t.Fatal(err)
	}
	usage := core.ModelUsage{Source: "refine_review", Provider: "local", ModelID: "fixture", Usage: core.ModelTokenUsage{InputTokens: 4, OutputTokens: 3, TotalTokens: 7}}
	if err := sink.AppendModelUsage(context.Background(), "stale-session", usage); err == nil {
		t.Fatal("persisted usage from the previous session")
	}
	if err := sink.AppendModelUsage(context.Background(), store.SessionID(), usage); err != nil {
		t.Fatal(err)
	}
	if len(billed) != 1 || billed[0].Usage.TotalTokens != usage.Usage.TotalTokens || billed[0].Model == nil || *billed[0].Model != [2]string{usage.Provider, usage.ModelID} {
		t.Fatalf("expected one billed notification after the accepted write: %+v", billed)
	}
	reopened, err := OpenSessionFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	if reopened == nil || len(reopened.Entries) != 1 {
		t.Fatalf("expected one durable usage row: %+v", reopened)
	}
	entry := reopened.Entries[0]
	var got core.ModelUsage
	if entry.Type != "custom" || rawStringValue(entry.Fields["customType"]) != core.ModelUsageCustomType || json.Unmarshal(entry.Fields["data"], &got) != nil || got != usage {
		t.Fatalf("unexpected model usage row: %+v", entry)
	}
}

func TestWireAgentEngineDoesNotBypassFailedInboxAdmission(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	engine := &WiredAgentEngine{}
	failure := errors.New("mailbox failed")
	fallback := false
	WireAgentEngine(engine, EngineWiring{InboxEnabled: func() bool { return true }, AdmitInboxNotice: func(core.KernelNotice) (bool, error) { return false, failure }, AdmitKernelNotice: func(core.KernelNotice) error { fallback = true; return nil }})
	if err := engine.WorkerCallbacks().KernelNotice(core.KernelNotice{}); !errors.Is(err, failure) || fallback {
		t.Fatalf("failure=%v fallback=%t", err, fallback)
	}
}

func TestWireAgentEngineFallsBackWhenInboxAdmissionRejects(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	engine := &WiredAgentEngine{}
	kernel := 0
	bash := 0
	WireAgentEngine(engine, EngineWiring{InboxEnabled: func() bool { return true }, AdmitInboxNotice: func(core.KernelNotice) (bool, error) { return false, nil }, AdmitKernelNotice: func(core.KernelNotice) error { kernel++; return nil }, WithdrawBashNotice: func(core.BashConsumedNotice) error { bash++; return nil }})
	callbacks := engine.WorkerCallbacks()
	callbacks.KernelNotice(core.KernelNotice{})
	callbacks.BashConsumed(core.BashConsumedNotice{})
	if kernel != 1 || bash != 1 {
		t.Fatalf("kernel=%d bash=%d", kernel, bash)
	}
}
func TestWireAgentEngineDropsNoticesForClosedSession(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	engine := &WiredAgentEngine{}
	kernel := 0
	WireAgentEngine(engine, EngineWiring{SessionClosed: func() bool { return true }, AdmitKernelNotice: func(core.KernelNotice) error { kernel++; return nil }})
	engine.WorkerCallbacks().KernelNotice(core.KernelNotice{})
	if kernel != 0 {
		t.Fatalf("closed session received %d notices", kernel)
	}
}

func TestWireAgentEngineRechecksClosedAfterInboxRejects(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	engine := &WiredAgentEngine{}
	closedChecks, kernel := 0, 0
	WireAgentEngine(engine, EngineWiring{
		SessionClosed:     func() bool { closedChecks++; return closedChecks > 1 },
		InboxEnabled:      func() bool { return true },
		AdmitInboxNotice:  func(core.KernelNotice) (bool, error) { return false, nil },
		AdmitKernelNotice: func(core.KernelNotice) error { kernel++; return nil },
	})
	engine.WorkerCallbacks().KernelNotice(core.KernelNotice{})
	if closedChecks != 2 || kernel != 0 {
		t.Fatalf("closed checks=%d kernel admissions=%d", closedChecks, kernel)
	}
}

func TestWireAgentEngineForwardsWorkerCallbacks(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	engine := &WiredAgentEngine{}
	calls := 0
	wiring := EngineWiring{
		AutonomousAdmission: func(string, uint64) error { calls++; return nil }, AutonomousQueuePurge: func() error { calls++; return nil },
		GoalAdmissionProbe: func() bool { calls++; return true }, GoalAdmission: func(any) error { calls++; return nil }, GoalQueuePurge: func() error { calls++; return nil },
		LateAgentMessage: func(string, string) { calls++ }, RegisteredJobsProbe: func() bool { calls++; return true },
		SummaryDelta: func(string) { calls++ }, RefinementCompletion: func(RefinementPending) { calls++ }, ProgressNote: func(string, uint64) { calls++ },
	}
	WireAgentEngine(engine, wiring)
	c := engine.WorkerCallbacks()
	c.AutonomousAdmission("", 0)
	c.AutonomousQueuePurge()
	c.GoalAdmissionProbe()
	c.GoalAdmission(nil)
	c.GoalQueuePurge()
	c.LateAgentMessage("", "")
	c.RegisteredJobsProbe()
	c.SummaryDelta("")
	c.RefinementCompletion(nil)
	c.ProgressNote("", 0)
	if calls != 10 {
		t.Fatalf("callbacks invoked=%d, want 10", calls)
	}
}

func TestWireAgentEngineInstallsCallbacksOnAgentSessionEngine(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	engine := &AgentSessionEngine{}
	calls := 0
	WireAgentEngine(engine, EngineWiring{
		AutonomousAdmission: func(string, uint64) error { calls++; return nil }, AutonomousQueuePurge: func() error { calls++; return nil },
		GoalAdmissionProbe: func() bool { calls++; return true }, GoalAdmission: func(any) error { calls++; return nil }, GoalQueuePurge: func() error { calls++; return nil },
		LateAgentMessage: func(string, string) { calls++ }, RegisteredJobsProbe: func() bool { calls++; return true },
		SummaryDelta: func(string) { calls++ }, RefinementCompletion: func(RefinementPending) { calls++ },
		AdmitKernelNotice: func(core.KernelNotice) error { calls++; return nil }, WithdrawBashNotice: func(core.BashConsumedNotice) error { calls++; return nil }, ProgressNote: func(string, uint64) { calls++ },
	})
	engine.AdmitAutonomous("")
	engine.PurgeAutonomousQueue()
	if !engine.ProbeGoalAdmission() {
		t.Fatal("goal probe returned false")
	}
	engine.AdmitGoal(GoalTurnEndWork{Text: "goal continuation"})
	engine.PurgeGoalQueue()
	engine.EmitLateAgentMessage("", "")
	if !engine.HasRegisteredJobs() {
		t.Fatal("registered-jobs probe returned false")
	}
	engine.EmitSummaryDelta("")
	engine.EmitRefinementCompletion(nil)
	engine.DispatchKernelNotice(core.KernelNotice{})
	engine.DispatchBashConsumed(core.BashConsumedNotice{})
	engine.EmitWorkerProgressNote("", 0)
	if calls != 12 {
		t.Fatalf("callbacks invoked=%d, want 12", calls)
	}
}

func TestKernelHostHandlerKeepsOriginatingAdmission(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	engine := &AgentSessionEngine{}
	engine.SetWorkerCallbacks(EngineCallbacks{KernelNotice: func(core.KernelNotice) error { return errEngineSessionReplaced }})
	handlers := engine.ExtraHostHandlers()
	called := false
	engine.SetWorkerCallbacks(EngineCallbacks{KernelNotice: func(core.KernelNotice) error { called = true; return nil }})
	handler, ok := handlers.Get(core.BASH_COMPLETED_REQUEST_TYPE)
	if !ok {
		t.Fatal("bash completion handler missing")
	}
	_, err := handler(core.HostRequestPayload{Data: json.RawMessage(`{"pid":1,"command":"old","exitCode":0}`)})
	if !errors.Is(err, errEngineSessionReplaced) || called {
		t.Fatalf("old handler reached replacement callback: err=%v called=%v", err, called)
	}
}
