package daemon

import (
	"context"
	"encoding/json"
	"github.com/csmoke66/beehive/internal/core"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestWaitForIdleDoesNotWaitForBusySessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	done := make(chan error, 1)
	release := worker.holdSessionLoopForTest(t)
	defer release()
	go func() { done <- worker.WaitForIdle(context.Background()) }()
	var early bool
	var err error
	select {
	case err = <-done:
		early = true
	case <-time.After(2 * time.Second):
	}
	release()
	if !early {
		<-done
		t.Fatal("idle reader waited for busy session loop")
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestCompactionAdmissionWaitsForSessionLoop(t *testing.T) {
	engine, err := NewScriptedEngine(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{}, engine)
	setCreatedForTest(worker)
	ctx, cancel := context.WithCancel(context.Background())
	loop := newSessionLoop(ctx, worker.Core)
	worker.sessionMu.Lock()
	worker.sessionLoop, worker.sessionRefs = loop, 1
	worker.sessionMu.Unlock()
	changed := worker.stateChanged
	entered, unblock := make(chan struct{}), make(chan struct{})
	barrier := make(chan error, 1)
	go func() {
		barrier <- loop.Do(context.Background(), func(*SessionCore) error { close(entered); <-unblock; return nil })
	}()
	<-entered
	done := make(chan DaemonResponse, 1)
	go func() { done <- worker.HandleCompaction(context.Background(), json.RawMessage(`{}`)) }()
	var early bool
	select {
	case <-changed:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	<-done
	cancel()
	<-loop.stopped
	if early {
		t.Fatal("compaction state bypassed the session loop")
	}
}

type blockedCompactionEngine struct {
	*ScriptedEngine
	started chan struct{}
	release chan struct{}
}

func (e *blockedCompactionEngine) RunCompaction(context.Context, CompactionRequest) (CompactionOutcome, error) {
	close(e.started)
	<-e.release
	return CompactionOutcome{Kind: "skipped", Message: "not needed"}, nil
}

func TestCompactionNetworkWorkLeavesSessionLoopResponsive(t *testing.T) {
	scripted, err := NewScriptedEngine(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	engine := &blockedCompactionEngine{ScriptedEngine: scripted, started: make(chan struct{}), release: make(chan struct{})}
	worker := NewWorker(WorkerConfig{}, engine)
	setCreatedForTest(worker)
	done := make(chan DaemonResponse, 1)
	go func() { done <- worker.HandleCompaction(context.Background(), json.RawMessage(`{}`)) }()
	select {
	case <-engine.started:
	case <-time.After(2 * time.Second):
		close(engine.release)
		t.Fatal("compaction did not start")
	}
	loop, release := worker.acquireSessionLoop()
	checked := make(chan error, 1)
	go func() { checked <- loop.Do(context.Background(), func(*SessionCore) error { return nil }) }()
	var early bool
	var loopErr error
	select {
	case loopErr = <-checked:
		early = true
	case <-time.After(2 * time.Second):
	}
	close(engine.release)
	<-done
	if !early {
		loopErr = <-checked
	}
	release()
	if !early {
		t.Fatal("compaction network work blocked the session loop")
	}
	if loopErr != nil {
		t.Fatal(loopErr)
	}
}

type compactionGoalTestEngine struct{ *ScriptedEngine }

func (*compactionGoalTestEngine) ReleaseGoalContinuationHandle(*atomic.Bool) {}

func TestPostCompactionGoalRefusesFailedMailbox(t *testing.T) {
	engine, err := NewScriptedEngine(json.RawMessage(`{"goal":{"status":"active","objective":"finish","message":"continue"},"compaction":{"responses":[{"summary":"compact","tokensBefore":32}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, &compactionGoalTestEngine{engine})
	setCreatedForTest(worker)
	mailbox, err := openTestMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	worker.mailbox = mailbox
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	response := worker.handleCompaction(context.Background(), json.RawMessage(`{}`), compactionQueued)
	if response.Success || len(worker.Core.followUpItems()) != 0 {
		t.Fatalf("post-compaction goal admitted on failure: response=%+v queue=%+v", response, worker.Core.followUpItems())
	}
}

func TestWorkerRequireCreatedRejectsInitializationAndShutdown(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	if err := worker.requireCreated("set_model"); err == nil || err.Error() != "Session is still initializing" {
		t.Fatalf("requireCreated during initialization = %v", err)
	}
	setCreatedForTest(worker)
	worker.mutateCoreForTest(t, func(c *SessionCore) { c.ShutdownRequested = true })
	if err := worker.requireCreated("set_model"); err == nil || err.Error() != "Session is shutting down" {
		t.Fatalf("requireCreated during shutdown = %v", err)
	}
}

func TestIdleGateWaitAndLifecycleClassification(t *testing.T) {
	gate := NewIdleGate()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if gate.Wait(ctx) {
		t.Fatal("cancelled wait succeeded")
	}
	gate.SetIdle(true)
	if !gate.Wait(context.Background()) {
		t.Fatal("idle wait failed")
	}
	if activeLifecycle("subagent", true, false) != "live" || activeLifecycle("top-level", true, true) != "live" || activeLifecycle("top-level", true, false) != "draft" {
		t.Fatal("unexpected lifecycle classification")
	}
}

func TestSessionWorkGateWaitsForTurnAndCompaction(t *testing.T) {
	gate := NewSessionWorkGate()
	gate.Set(SessionWorkState{Busy: true, Compacting: true})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan bool, 1)
	go func() { done <- gate.WaitSettled(ctx) }()
	gate.Set(SessionWorkState{Compacting: true})
	select {
	case <-done:
		t.Fatal("wait returned while compaction remained active")
	default:
	}
	gate.Set(SessionWorkState{})
	if !<-done {
		t.Fatal("wait did not settle")
	}
}

func TestSessionWorkIdleMatchesQueueAndPauseRules(t *testing.T) {
	if !(SessionWorkState{}).Idle(0, 0, false) {
		t.Fatal("empty queue is not idle")
	}
	if (SessionWorkState{}).Idle(1, 0, false) {
		t.Fatal("queued work should prevent idle")
	}
	if !(SessionWorkState{}).Idle(1, 0, true) {
		t.Fatal("paused input should permit idle")
	}
	if (SessionWorkState{Busy: true}).Idle(0, 0, true) {
		t.Fatal("busy turn should prevent idle")
	}
}

func TestWorkerWaitForIdleTracksBusyAndQueuedState(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	worker.Core.Busy = true
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- worker.WaitForIdle(ctx) }()
	worker.mutateCoreForTest(t, func(c *SessionCore) { c.Busy = false })
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("idle waiter did not wake")
	}
	worker.Core.setQueue(LaneSteering, []QueuedItem{{Message: "queued"}})
	worker.Core.QueuedInputSuspended = true
	if err := worker.WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
}

type compactionOutcomeEngineForTest struct {
	*ScriptedEngine
	outcome CompactionOutcome
}

func (e *compactionOutcomeEngineForTest) RunCompaction(context.Context, CompactionRequest) (CompactionOutcome, error) {
	return e.outcome, nil
}

func TestHandleCompactionPersistsEntryBeforeIpythonState(t *testing.T) {
	base, err := NewScriptedEngine(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	path := "session"
	header := `{"type":"session","version":3,"id":"session","timestamp":"2026-01-01T00:00:00Z","cwd":"/tmp"}`
	transcripts, err := core.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Create(context.Background(), path, header); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	engine := &compactionOutcomeEngineForTest{
		ScriptedEngine: base,
		outcome: CompactionOutcome{Kind: "compacted", Run: &CompactionRun{
			Result:       json.RawMessage(`{"summary":"short","firstKeptEntryId":"first","tokensBefore":20,"details":{"readFiles":["result"]},"extra":true}`),
			Entry:        json.RawMessage(`{"summary":"short","firstKeptEntryId":"first","tokensBefore":20,"details":{"readFiles":["a"]},"fromHook":false}`),
			IpythonState: json.RawMessage(`{"role":"custom","customType":"ipython_state","content":"state","display":true}`),
		}},
	}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session", AgentDir: dir}, engine)
	worker.Core.Store = store
	worker.Core.CWD = dir
	setCreatedForTest(worker)
	events := worker.Events.Subscribe()
	response := worker.HandleCompaction(context.Background(), json.RawMessage(`{"type":"compact","id":"compact-1"}`))
	if !response.Success {
		message := "unknown error"
		if response.Error != nil {
			message = *response.Error
		}
		t.Fatalf("manual compaction failed: %s", message)
	}
	want := `{"details":{"readFiles":["a"]},"firstKeptEntryId":"first","summary":"short","tokensBefore":20}`
	if got, _ := json.Marshal(response.Data); string(got) != want {
		t.Errorf("manual compaction reply = %s, want %s", got, want)
	}
	var end json.RawMessage
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for end == nil {
		var frame struct {
			Event json.RawMessage `json:"event"`
		}
		var outbound OutboundFrame
		select {
		case outbound = <-events:
		case <-deadline.C:
			t.Fatal("timed out waiting for compaction end")
		}
		if err := json.Unmarshal(outbound.Payload, &frame); err != nil {
			t.Fatal(err)
		}
		var event struct {
			Type   string          `json:"type"`
			Result json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(frame.Event, &event); err != nil {
			t.Fatal(err)
		}
		if event.Type == "compaction_end" {
			end = event.Result
		}
	}
	var gotResult, wantResult any
	if err := json.Unmarshal(end, &gotResult); err != nil {
		t.Fatalf("missing compaction end result: %v", err)
	}
	if err := json.Unmarshal(engine.outcome.Run.Result, &wantResult); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotResult, wantResult) {
		t.Errorf("end result = %s, want %s", end, engine.outcome.Run.Result)
	}
	if len(store.Entries) != 2 || store.Entries[0].Type != "compaction" || store.Entries[1].Type != "custom_message" {
		t.Fatalf("persisted entries are not in Rust order: %#v", store.Entries)
	}
	fields := store.Entries[1].Fields
	wantFields := map[string]json.RawMessage{
		"customType": json.RawMessage(`"ipython_state"`), "content": json.RawMessage(`"state"`),
		"display": json.RawMessage(`true`), "details": json.RawMessage(`null`),
	}
	if !reflect.DeepEqual(fields, wantFields) {
		t.Fatalf("state notice row = %v, want %v", fields, wantFields)
	}
}
