package daemon

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/csmoke66/beehive/internal/core"
)

func TestWorkflowInputAdmissionSerdeNumbers(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "fixture")
	dir := t.TempDir()
	fields := core.Fields{"value": {Kind: core.FieldInteger, Required: true}}
	if err := core.CreateWorkflow(dir, "fixture", core.Workflow{Version: 1, Model: "openai/gpt-4", Prompt: "fixture", InputFields: fields, OutputFields: core.Fields{}}); err != nil {
		t.Fatal(err)
	}
	host := NewSupervisorChildSessions(nil, dir, "parent", "")
	parent := filepath.Join(dir, "parent.jsonl")
	host.SetIdentity(ParentIdentity{CWD: &dir, SessionFile: &parent, RLMMaxDepth: 3})
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{`{"value":1}`, ""},
		{`{"value":1.0}`, "wrong type"},
		{`{"value":1e400,"value":1}`, "number"},
		{`{"value":18446744073709551616}`, "wrong type"},
		{`{"value":-0}`, "wrong type"},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			_, err := PrepareWorkflowAdmission(host, "fixture", json.RawMessage(tc.raw))
			if tc.want == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("error = %v, want %s", err, tc.want)
			}
		})
	}
}

func TestTargetedWorkflowRetainsRawInputForAdmission(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "fixture")
	dir := t.TempDir()
	fields := core.Fields{"value": {Kind: core.FieldInteger, Required: true}}
	if err := core.CreateWorkflow(dir, "fixture", core.Workflow{Version: 1, Model: "openai/gpt-4", Prompt: "fixture", InputFields: fields, OutputFields: core.Fields{}}); err != nil {
		t.Fatal(err)
	}
	host := NewSupervisorChildSessions(NewSupervisorLink(filepath.Join(dir, "missing")), dir, "parent", "")
	parent := filepath.Join(dir, "parent.jsonl")
	host.SetIdentity(ParentIdentity{CWD: &dir, SessionFile: &parent, RLMMaxDepth: 3})
	worker := NewWorker(WorkerConfig{AgentDir: dir}, &AgentSessionEngine{children: host})
	worker.Core.Created = true
	worker.Core.CWD = dir
	synctest.Test(t, func(t *testing.T) {
		invalid := worker.StartWorkflow(json.RawMessage(`{"name":"fixture","input":{"value":1e400,"value":1}}`))
		if invalid.Success {
			t.Fatal("accepted overwritten invalid number")
		}
		response := worker.StartWorkflow(json.RawMessage(`{"name":"fixture","input":{"value":-0}}`))
		if !response.Success {
			t.Fatalf("start: %v", response.Error)
		}
		synctest.Wait()
		host.workflows.mu.Lock()
		defer host.workflows.mu.Unlock()
		for _, run := range host.workflows.runs {
			if run.state != "failed" || run.err == nil || !strings.Contains(*run.err, "wrong type") {
				t.Fatalf("run = %+v", run)
			}
			return
		}
		t.Fatal("missing run")
	})
}
