package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/types"

	"github.com/csmoke66/beehive/internal/core"
)

func TestWorkflowIdleAdmissionWaitsForSessionLoop(t *testing.T) {
	w := NewWorker(WorkerConfig{}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	loop := newSessionLoop(ctx, w.Core)
	w.sessionMu.Lock()
	w.sessionLoop, w.sessionRefs = loop, 1
	w.sessionMu.Unlock()
	entered, unblock := make(chan struct{}), make(chan struct{})
	barrier := make(chan error, 1)
	go func() {
		barrier <- loop.Do(context.Background(), func(*SessionCore) error { close(entered); <-unblock; return nil })
	}()
	<-entered
	task := workflowTask{w: w, session: w.Core.Generation}
	done := make(chan bool, 1)
	go func() { done <- task.awaitIdleAdmission() }()
	var early, admitted bool
	select {
	case admitted = <-done:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	if !early {
		admitted = <-done
	}
	cancel()
	<-loop.stopped
	if early {
		t.Fatal("workflow idle admission bypassed the session loop")
	}
	if !admitted {
		t.Fatal("idle workflow was not admitted")
	}
}

func TestWorkflowMemoryRewriteRequiresAndAppliesOutputField(t *testing.T) {
	var applied string
	backup, err := workflowMemoryRewrite(json.RawMessage(`{"memories":[1]}`), "memories", func(value json.RawMessage) (string, error) { applied = string(value); return "/backup", nil })
	if err != nil || backup != "/backup" || applied != `[1]` {
		t.Fatalf("backup=%q applied=%s err=%v", backup, applied, err)
	}
	if _, err := workflowMemoryRewrite(json.RawMessage(`{}`), "memories", func(json.RawMessage) (string, error) { return "", nil }); err == nil {
		t.Fatal("missing field accepted")
	}
	boom := errors.New("disk full")
	_, err = workflowMemoryRewrite(json.RawMessage(`{"memories":[]}`), "memories", func(json.RawMessage) (string, error) { return "", boom })
	if err == nil || !strings.Contains(err.Error(), "apply workflow memory rewrite") {
		t.Fatalf("err=%v", err)
	}
}

func TestEnqueueWorkflowContinuationUsesBusyLane(t *testing.T) {
	core := NewSessionCore("session")
	core.Busy = true
	enqueueWorkflowContinuation(core, LaneFollowUp, workflowContinuation("run", true))
	if len(core.steeringItems()) != 0 || len(core.followUpItems()) != 1 || core.followUpItems()[0].Policy != TurnQueued || !core.followUpItems()[0].QueueVisible {
		t.Fatalf("core=%+v", core)
	}
	core.Busy = false
	enqueueWorkflowContinuation(core, LaneSteering, workflowContinuation("idle", false))
	if len(core.steeringItems()) != 1 || core.steeringItems()[0].Policy != TurnDirect || core.steeringItems()[0].QueueVisible {
		t.Fatalf("core=%+v", core)
	}
}

func TestWorkflowResultTextPreservesObjectOrder(t *testing.T) {
	description := describeWorkflowResult("review", json.RawMessage(`{"z":{"b":2,"a":"<tag>"},"a":9007199254740993}`), nil, "", "")
	want := "Workflow review\n{\n  \"z\": {\n    \"b\": 2,\n    \"a\": \"<tag>\"\n  },\n  \"a\": 9007199254740993\n}"
	if description.Text != want {
		t.Fatalf("text = %q, want %q", description.Text, want)
	}
}

func TestWorkflowResultCustomRowShape(t *testing.T) {
	description := describeWorkflowResult("review", json.RawMessage(`{"recordId":9007199254740993}`), nil, "", "")
	row := workflowResultCustomRow("review", description, 123, "slash-command-result")
	var got map[string]json.RawMessage
	if err := json.Unmarshal(row, &got); err != nil {
		t.Fatal(err)
	}
	var role, content string
	var display bool
	var timestamp uint64
	_ = json.Unmarshal(got["role"], &role)
	_ = json.Unmarshal(got["content"], &content)
	_ = json.Unmarshal(got["display"], &display)
	_ = json.Unmarshal(got["timestamp"], &timestamp)
	if role != "custom" || !display || timestamp != 123 || !strings.HasPrefix(content, "Workflow review\n") {
		t.Fatalf("row=%s", row)
	}
	var details struct {
		Output struct {
			RecordID uint64 `json:"recordId"`
		} `json:"output"`
	}
	if err := json.Unmarshal(got["details"], &details); err != nil || details.Output.RecordID != 9007199254740993 {
		t.Fatalf("persisted workflow output changed: %s (%v)", got["details"], err)
	}
}

func TestWorkflowResultEnvelope(t *testing.T) {
	for _, tc := range []struct {
		name        string
		value       any
		err         error
		wantDetails string
		wantState   string
		wantOutput  string
	}{
		{"success", map[string]any{"record": json.Number("9007199254740993")}, nil, `{"workflow":"fixture","severity":"info","output":{"record":9007199254740993}}`, "completed", `{"record":9007199254740993}`},
		{"ordered", json.RawMessage(`{"z":{"b":2,"a":1},"a":[{"y":4,"x":3}]}`), nil, `{"workflow":"fixture","severity":"info","output":{"z":{"b":2,"a":1},"a":[{"y":4,"x":3}]}}`, "completed", `{"z":{"b":2,"a":1},"a":[{"y":4,"x":3}]}`},
		{"cancelled", nil, errors.New("context canceled"), `{"workflow":"fixture","severity":"error","error":"context canceled"}`, "failed", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			worker := &Worker{Core: NewSessionCore("session")}
			worker.Core.Generation = "session"
			worker.Core.Store = NewSessionFile(t.TempDir(), nil, 0)
			registry := NewWorkflowRunRegistry()
			id, _ := registry.Begin("session", "fixture", json.RawMessage(`{}`))
			workflowTask{w: worker, runs: registry, session: "session", runID: id, name: "fixture"}.complete(tc.value, tc.err)
			entries := worker.Core.Store.Entries
			if len(entries) != 1 {
				t.Fatalf("entries: %+v", entries)
			}
			var got, want map[string]json.RawMessage
			if err := json.Unmarshal(entries[0].Fields["details"], &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tc.wantDetails), &want); err != nil {
				t.Fatal(err)
			}
			for key, value := range want {
				if string(got[key]) != string(value) {
					t.Errorf("details %s = %s, want %s", key, got[key], value)
				}
			}
			status, _ := registry.Status(id)
			var envelope struct {
				State  string          `json:"state"`
				Output json.RawMessage `json:"output"`
				Error  string          `json:"error"`
			}
			if err := json.Unmarshal(status, &envelope); err != nil {
				t.Fatal(err)
			}
			if envelope.State != tc.wantState || (tc.err == nil && string(envelope.Output) != tc.wantOutput) || (tc.err != nil && envelope.Error != tc.err.Error()) {
				t.Fatalf("status: %s", status)
			}
		})
	}
}

func TestWorkflowContextRewriteFailureDoesNotContinue(t *testing.T) {
	worker := &Worker{Core: NewSessionCore("session")}
	worker.Core.Generation = "session"
	worker.Core.Store = NewSessionFile(t.TempDir(), nil, 0)
	registry := NewWorkflowRunRegistry()
	id, _ := registry.Begin("session", "rewrite", json.RawMessage(`{}`))
	task := workflowTask{w: worker, runs: registry, session: "session", runID: id, name: "rewrite", contextField: "summary", continueTurn: true}
	task.complete(map[string]any{"summary": "  "}, nil)
	status, _ := registry.Status(id)
	var result struct {
		State string `json:"state"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(status, &result); err != nil {
		t.Fatal(err)
	}
	if result.State != "failed" || result.Error == "" {
		t.Fatalf("status: %s", status)
	}
	if len(worker.Core.steeringItems()) != 0 || len(worker.Core.followUpItems()) != 0 {
		t.Fatal("continued after context rewrite failed")
	}
}

func TestWorkflowResultDoesNotRewriteMemoryAfterSessionChange(t *testing.T) {
	dir := t.TempDir()
	scope := core.HarnessScopeGlobal
	state := core.EmptyHarnessState()
	state.Entries[core.RefinementKindMemory]["one"] = core.HarnessEntry{ID: "one", Kind: core.RefinementKindMemory, Title: "before", Content: "text", Path: "general", Scope: &scope, Version: 1}
	path, err := core.SaveHarnessState(dir, state)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	memories, err := core.ReadWorkflowMemories(dir, scope)
	if err != nil {
		t.Fatal(err)
	}
	memories[0].Title = "after"
	worker := &Worker{Core: NewSessionCore("new")}
	registry := NewWorkflowRunRegistry()
	id, _ := registry.Begin("old", "rewrite", json.RawMessage(`{}`))
	task := workflowTask{w: worker, runs: registry, session: "old", runID: id, name: "rewrite", memoryApply: &workflowMemoryApply{field: "memories", dir: dir, scope: scope}}
	task.complete(map[string]any{"memories": memories}, nil)
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("stale workflow rewrote memory")
	}
}

type workflowLockProbe struct {
	*ScriptedEngine
	worker *Worker
	locked bool
}

func (e *workflowLockProbe) RebuildSessionContext(_ []types.FileEntry, _ core.GoalBranchReload) error {
	if e.worker.Mu.TryLock() {
		e.worker.unlockCore()
	} else {
		e.locked = true
	}
	return nil
}

func TestWorkflowRebuildDoesNotHoldWorkerLock(t *testing.T) {
	worker := &Worker{Core: NewSessionCore("session")}
	engine := &workflowLockProbe{ScriptedEngine: &ScriptedEngine{}, worker: worker}
	worker.Engine = engine
	worker.Core.Generation = "session"
	worker.Core.Store = NewSessionFile(t.TempDir(), nil, 0)
	registry := NewWorkflowRunRegistry()
	id, _ := registry.Begin("session", "rewrite", json.RawMessage(`{}`))
	task := workflowTask{w: worker, runs: registry, session: "session", runID: id, name: "rewrite", contextField: "summary"}
	task.complete(map[string]any{"summary": "context"}, nil)
	if engine.locked {
		t.Fatal("branch rebuild held worker lock while acquiring goal lock")
	}
}

type workflowFailingRebuilder struct{ *ScriptedEngine }

func (e *workflowFailingRebuilder) RebuildSessionContext(_ []types.FileEntry, _ core.GoalBranchReload) error {
	return errors.New("rebuild failed")
}

func TestWorkflowContextRebuildFailureDoesNotContinue(t *testing.T) {
	worker := &Worker{Core: NewSessionCore("session"), Engine: &workflowFailingRebuilder{&ScriptedEngine{}}}
	worker.Core.Generation = "session"
	worker.Core.Store = NewSessionFile(t.TempDir(), nil, 0)
	registry := NewWorkflowRunRegistry()
	id, _ := registry.Begin("session", "rewrite", json.RawMessage(`{}`))
	task := workflowTask{w: worker, runs: registry, session: "session", runID: id, name: "rewrite", contextField: "summary", continueTurn: true}
	task.complete(map[string]any{"summary": "context"}, nil)
	status, _ := registry.Status(id)
	var result struct {
		State string `json:"state"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(status, &result); err != nil {
		t.Fatal(err)
	}
	if result.State != "failed" || !strings.Contains(result.Error, "rebuild failed") {
		t.Fatalf("status: %s", status)
	}
	if len(worker.Core.steeringItems()) != 0 || len(worker.Core.followUpItems()) != 0 {
		t.Fatal("continued after context rebuild failed")
	}
	entries := worker.Core.Store.Entries
	var details map[string]any
	if err := json.Unmarshal(entries[len(entries)-1].Fields["details"], &details); err != nil || details["severity"] != "error" {
		t.Fatalf("last entry: %+v, %v", entries[len(entries)-1], err)
	}
}

func TestWorkflowResultPersistenceFailureDoesNotContinue(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	worker.lockCore()
	worker.Core.Generation = "session"
	worker.Core.Store = NewSessionFile(t.TempDir(), nil, 0)
	worker.Core.Store.Path = t.TempDir()
	worker.Core.Compacting = true
	worker.unlockCore()
	registry := NewWorkflowRunRegistry()
	id, _ := registry.Begin("session", "result", json.RawMessage(`{}`))
	task := workflowTask{w: worker, runs: registry, session: "session", runID: id, name: "result", continueTurn: true, appliesState: true}
	task.complete(map[string]any{"ok": true}, nil)
	status, _ := registry.Status(id)
	var result struct {
		State string `json:"state"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(status, &result); err != nil {
		t.Fatal(err)
	}
	if result.State != "failed" || !strings.Contains(result.Error, "persist workflow result") {
		t.Fatalf("status: %s", status)
	}
	snapshot := worker.coreSnapshot()
	if snapshot.Compacting || snapshot.SteeringCount != 0 || snapshot.FollowUpCount != 0 {
		t.Fatalf("failed result left work queued: %+v", snapshot)
	}
}

func TestWorkflowContinuationMailboxFailureAndRetry(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail bool
	}{{"mailbox failure", true}, {"retry", false}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
			mailbox, err := core.OpenMailbox(filepath.Join(dir, "mailbox"))
			if err != nil {
				t.Fatal(err)
			}
			if tc.fail {
				if err := mailbox.Close(); err != nil {
					t.Fatal(err)
				}
			} else {
				defer mailbox.Close()
			}
			worker.lockCore()
			worker.Core.Generation = "session"
			worker.Core.Store = NewSessionFile(dir, nil, 0)
			worker.unlockCore()
			worker.mailbox = mailbox
			registry := NewWorkflowRunRegistry()
			id, _ := registry.Begin("session", "result", json.RawMessage(`{}`))
			task := workflowTask{w: worker, runs: registry, session: "session", runID: id, name: "result", continueTurn: true}
			task.complete(map[string]any{"ok": true}, nil)
			if !tc.fail {
				task.complete(map[string]any{"ok": true}, nil)
			}
			status, _ := registry.Status(id)
			var result struct {
				State string `json:"state"`
				Error string `json:"error"`
			}
			if err := json.Unmarshal(status, &result); err != nil {
				t.Fatal(err)
			}
			snapshot := worker.coreSnapshot()
			if tc.fail {
				if result.State != "failed" || !strings.Contains(result.Error, "persist workflow continuation") || snapshot.SteeringCount+snapshot.FollowUpCount != 0 {
					t.Fatalf("failed admission: status=%s queue=%d/%d", status, snapshot.SteeringCount, snapshot.FollowUpCount)
				}
			} else if result.State != "completed" || snapshot.SteeringCount+snapshot.FollowUpCount != 1 || len(mailbox.Pending()) != 1 {
				t.Fatalf("duplicate retry: status=%s queue=%d/%d pending=%+v", status, snapshot.SteeringCount, snapshot.FollowUpCount, mailbox.Pending())
			}
		})
	}
}

func TestWorkflowContextPersistenceFailureDoesNotContinue(t *testing.T) {
	worker := &Worker{Core: NewSessionCore("session"), Engine: &workflowFailingRebuilder{&ScriptedEngine{}}}
	worker.Core.Generation = "session"
	worker.Core.Store = NewSessionFile(t.TempDir(), nil, 0)
	worker.Core.Store.Path = t.TempDir()
	registry := NewWorkflowRunRegistry()
	id, _ := registry.Begin("session", "rewrite", json.RawMessage(`{}`))
	task := workflowTask{w: worker, runs: registry, session: "session", runID: id, name: "rewrite", contextField: "summary", continueTurn: true}
	task.complete(map[string]any{"summary": "context"}, nil)
	status, _ := registry.Status(id)
	var result struct {
		State string `json:"state"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(status, &result); err != nil {
		t.Fatal(err)
	}
	if result.State != "failed" || !strings.Contains(result.Error, "persist context rewrite") {
		t.Fatalf("status: %s", status)
	}
	if len(worker.Core.steeringItems()) != 0 || len(worker.Core.followUpItems()) != 0 {
		t.Fatal("continued after context persistence failed")
	}
}

// workflowRebuildObserver pauses a workflow during branch installation.
type workflowRebuildObserver struct {
	*ScriptedEngine
	started chan struct{}
	release chan struct{}
}

func (e *workflowRebuildObserver) RebuildSessionContext(_ []types.FileEntry, _ core.GoalBranchReload) error {
	close(e.started)
	<-e.release
	return nil
}

func TestWorkflowRebuildLeavesSessionLoopResponsive(t *testing.T) {
	engine := &workflowRebuildObserver{ScriptedEngine: &ScriptedEngine{}, started: make(chan struct{}), release: make(chan struct{})}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "old"}, engine)
	worker.lockCore()
	worker.Core.Store = NewSessionFile(t.TempDir(), nil, 0)
	worker.Core.Generation = "old"
	worker.unlockCore()
	registry := NewWorkflowRunRegistry()
	id, _ := registry.Begin("old", "rewrite", json.RawMessage(`{}`))
	task := workflowTask{w: worker, runs: registry, session: "old", runID: id, name: "rewrite", contextField: "summary"}
	done := make(chan struct{})
	go func() { task.complete(map[string]any{"summary": "old context"}, nil); close(done) }()
	<-engine.started
	loop, release := worker.acquireSessionLoop()
	checked := make(chan error, 1)
	go func() { checked <- loop.Do(context.Background(), func(*SessionCore) error { return nil }) }()
	var early bool
	var err error
	select {
	case err = <-checked:
		early = true
	case <-time.After(2 * time.Second):
	}
	close(engine.release)
	<-done
	if !early {
		err = <-checked
	}
	release()
	if !early {
		t.Fatal("workflow rebuild blocked the session loop")
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestWorkflowResultBlocksSessionReplacementDuringRebuild(t *testing.T) {
	engine := &workflowRebuildObserver{ScriptedEngine: &ScriptedEngine{}, started: make(chan struct{}), release: make(chan struct{})}
	worker := &Worker{Core: NewSessionCore("old"), Engine: engine}
	worker.Core.Store = NewSessionFile(t.TempDir(), nil, 0)
	worker.Core.Generation = "old"
	registry := NewWorkflowRunRegistry()
	id, _ := registry.Begin("old", "rewrite", json.RawMessage(`{}`))
	task := workflowTask{w: worker, runs: registry, session: "old", runID: id, name: "rewrite", contextField: "summary"}
	done := make(chan struct{})
	go func() {
		task.complete(map[string]any{"summary": "old context"}, nil)
		close(done)
	}()
	<-engine.started
	if worker.replacementGate.TryLock() {
		worker.replacementGate.Unlock()
		close(engine.release)
		<-done
		t.Fatal("session replacement could proceed during workflow branch rebuild")
	}
	close(engine.release)
	<-done
}

func TestStartWorkflowPreservesLargeIntegerInDispatchedPrompt(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "fixture")
	dir := t.TempDir()
	listener, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	fields := core.Fields{"record": {Kind: core.FieldInteger, Required: true}, "nested": {Kind: core.FieldObject, Required: true}}
	if err := core.CreateWorkflow(dir, "echo", core.Workflow{Version: 1, Model: "openai/gpt-4", Prompt: "Echo the input.", InputFields: fields, OutputFields: fields}); err != nil {
		t.Fatal(err)
	}
	host := NewSupervisorChildSessions(NewSupervisorLink(listener.Addr().String()), dir, "parent", "")
	parent := filepath.Join(dir, "parent.jsonl")
	host.SetIdentity(ParentIdentity{CWD: &dir, SessionFile: &parent, RLMMaxDepth: 3})
	worker := NewWorker(WorkerConfig{AgentDir: dir}, &AgentSessionEngine{children: host})
	setCreatedForTest(worker)
	worker.Core.CWD = dir
	prompt := make(chan string, 1)
	serverErr := make(chan error, 1)
	go func() {
		for range 3 {
			conn, err := listener.Accept()
			if err != nil {
				serverErr <- err
				return
			}
			fmt.Fprintln(conn, `{"type":"daemon_hello"}`)
			var env struct {
				Command struct {
					Type        string `json:"type"`
					SessionPath string `json:"sessionPath"`
					Message     string `json:"message"`
				} `json:"command"`
			}
			if err := json.NewDecoder(conn).Decode(&env); err != nil {
				conn.Close()
				serverErr <- err
				return
			}
			switch env.Command.Type {
			case "create":
				reply, _ := json.Marshal(map[string]any{"id": "link-1", "success": true, "data": map[string]any{"activeSessionId": "worker", "sessionFile": env.Command.SessionPath}})
				fmt.Fprintln(conn, string(reply))
			case "prompt_and_wait":
				prompt <- env.Command.Message
				fmt.Fprintln(conn, `{"id":"link-1","success":false,"error":"fixture stops after prompt"}`)
			case "kill":
				fmt.Fprintln(conn, `{"id":"link-1","success":true}`)
			default:
				serverErr <- fmt.Errorf("unexpected command %s", env.Command.Type)
				conn.Close()
				return
			}
			conn.Close()
		}
	}()
	response := worker.StartWorkflow(json.RawMessage(`{"name":"echo","input":{"record":9007199254740993,"nested":{"value":[9007199254740993]}}}`))
	if !response.Success {
		t.Fatalf("start workflow: %v", response.Error)
	}
	select {
	case got := <-prompt:
		if !strings.Contains(got, `"record":9007199254740993`) || !strings.Contains(got, `"value":[9007199254740993]`) {
			t.Fatalf("precision lost in dispatched prompt: %s", got)
		}
	case err := <-serverErr:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("workflow prompt not dispatched")
	}
	if err := host.cancelAndWaitWorkflows(t.Context()); err != nil {
		t.Fatal(err)
	}
}
