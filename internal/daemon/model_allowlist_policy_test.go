package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestWorkflowWithoutModelConstraintInheritsPolicy(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "sessions", "root.jsonl")
	log := filepath.Join(dir, "sessions", "child.jsonl")
	if err := os.MkdirAll(filepath.Dir(log), 0700); err != nil {
		t.Fatal(err)
	}
	writePassivationTranscript(t, log, "child", dir, &root, 1)
	if err := core.SetWorkflowPolicy(log, core.WorkflowRunPolicy{RunnerModel: "provider/runner"}); err != nil {
		t.Fatal(err)
	}
	policy, _, err := PolicyFor(dir, dir, &log, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if !policy.Allows("provider/child") {
		t.Fatalf("absent workflow model constraint denied child: %#v", policy)
	}
}

func TestProtectedWorkflowGrantDistinguishesAbsentAndEmptyModels(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "sessions", "root.jsonl")
	log := filepath.Join(dir, "sessions", "child.jsonl")
	if err := os.MkdirAll(filepath.Dir(log), 0700); err != nil {
		t.Fatal(err)
	}
	writePassivationTranscript(t, log, "child", dir, &root, 1)
	name := "protected"
	if err := core.SetWorkflowPolicy(log, core.WorkflowRunPolicy{RunnerModel: "provider/runner", AllowedModels: []string{}, OperatorWorkflow: &name}); err != nil {
		t.Fatal(err)
	}
	_, _, err := policyForWithGrant(dir, dir, &log, 1, false, func(string) (core.Workflow, error) {
		return core.Workflow{Model: "provider/runner"}, nil
	})
	if err == nil {
		t.Fatal("accepted grant with absent models for an explicitly empty snapshot")
	}
}

func TestSyncChildPolicyPreservesProvenance(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	engine.children = NewSupervisorChildSessions(nil, dir, "", "")
	id, script := "session-id", "child-script"
	engine.children.SetIdentity(ParentIdentity{SessionID: &id, ChildScript: &script})
	engine.syncChildModelPolicy()
	got := engine.children.Identity()
	if got.SessionID == nil || *got.SessionID != id || got.ChildScript == nil || *got.ChildScript != script {
		t.Fatalf("lost provenance: %#v", got)
	}
}
