package daemon

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"

	"github.com/csmoke66/beehive/internal/core"
)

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
	enqueueWorkflowContinuation(core, "run")
	if len(core.Steering) != 0 || len(core.FollowUp) != 1 || core.FollowUp[0].Policy != TurnQueued || !core.FollowUp[0].QueueVisible {
		t.Fatalf("core=%+v", core)
	}
	core.Busy = false
	enqueueWorkflowContinuation(core, "idle")
	if len(core.Steering) != 1 || core.Steering[0].Policy != TurnDirect || core.Steering[0].QueueVisible {
		t.Fatalf("core=%+v", core)
	}
}

func TestWorkflowResultTextSortsObjectKeys(t *testing.T) {
	description := describeWorkflowResult("review", json.RawMessage(`{"z":{"b":2,"a":"<tag>"},"a":9007199254740993}`), nil, "", "")
	want := "Workflow review\n{\n  \"a\": 9007199254740993,\n  \"z\": {\n    \"a\": \"<tag>\",\n    \"b\": 2\n  }\n}"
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
	if worker.Mu.TryLock() {
		worker.Mu.Unlock()
		close(engine.release)
		<-done
		t.Fatal("session replacement could proceed during workflow branch rebuild")
	}
	close(engine.release)
	<-done
}
