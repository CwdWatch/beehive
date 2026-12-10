package daemon

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestStartWorkflowQueuedReceiptBytes(t *testing.T) {
	dir := t.TempDir()
	field := "summary"
	definition := core.Workflow{Version: 1, Model: "openai/gpt-4", Prompt: "fixture", InputFields: core.Fields{}, OutputFields: core.Fields{field: {Kind: core.FieldString, Required: true}}, InteractiveApplyContextField: &field}
	if err := core.CreateWorkflow(dir, "fixture", definition); err != nil {
		t.Fatal(err)
	}
	host := NewSupervisorChildSessions(nil, dir, "parent", "")
	parent := filepath.Join(dir, "parent.jsonl")
	host.SetIdentity(ParentIdentity{CWD: &dir, SessionFile: &parent, RLMMaxDepth: 3})
	worker := NewWorker(WorkerConfig{AgentDir: dir}, &AgentSessionEngine{children: host})
	setCreatedForTest(worker)
	worker.Core.CWD = dir
	worker.Core.Busy = true
	defer func() {
		worker.mutateCoreForTest(t, func(core *SessionCore) {
			core.ShutdownRequested = true
		})
		worker.signalStateChanged()
	}()
	payload := json.RawMessage(`{"name":"fixture","input":{}}`)
	first := worker.StartWorkflow(payload)
	second := worker.StartWorkflow(payload)
	if !first.Success || !second.Success {
		t.Fatalf("start failed: %v %v", first.Error, second.Error)
	}
	var receipt struct {
		RunID string `json:"runId"`
	}
	raw, err := json.Marshal(first.Data)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &receipt); err != nil || receipt.RunID == "" {
		t.Fatalf("receipt: %s, %v", raw, err)
	}
	for _, tc := range []struct {
		data                  any
		started, deduplicated bool
	}{{first.Data, true, false}, {second.Data, false, true}} {
		got, err := json.Marshal(tc.data)
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf(`{"started":%t,"queued":true,"deduplicated":%t,"runId":%q}`, tc.started, tc.deduplicated, receipt.RunID)
		if string(got) != want {
			t.Errorf("receipt = %s, want %s", got, want)
		}
	}
}
