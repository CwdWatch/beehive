package core

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestSessionSubagentPolicyPreservesExplicitEmptyAllowlist(t *testing.T) {
	allowed := []string{}
	raw, err := json.Marshal(SessionSubagentPolicy{AllowedModels: allowed})
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"allowedModels":[]}` {
		t.Fatalf("wire: %s", raw)
	}
	var decoded SessionSubagentPolicy
	if err = json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.AllowedModels == nil || len(decoded.AllowedModels) != 0 {
		t.Fatalf("decoded allowlist: %#v", decoded.AllowedModels)
	}
}

func TestSessionSubagentPolicyEditsPersistIndependently(t *testing.T) {
	root := t.TempDir()
	log := filepath.Join(root, "sessions", "root.jsonl")
	if _, err := SetSubagentModelSelectors(log, []string{"provider/model"}); err != nil {
		t.Fatal(err)
	}
	effort := ThinkingLevelSetting("low")
	if _, err := SetSubagentEffort(log, &effort); err != nil {
		t.Fatal(err)
	}
	got, err := LoadSessionSubagentPolicy(log)
	if err != nil {
		t.Fatal(err)
	}
	if got.Effort == nil || *got.Effort != effort || len(got.AllowedModels) != 1 || got.AllowedModels[0] != "provider/model" || !got.ExactModelSelectors {
		t.Fatalf("policy: %#v", got)
	}
}

func TestWorkflowPolicyIsWriteOnce(t *testing.T) {
	log := filepath.Join(t.TempDir(), "sessions", "root.jsonl")
	policy := WorkflowRunPolicy{RunnerModel: "provider/model", AllowedModels: []string{}, Effort: nil}
	if err := SetWorkflowPolicy(log, policy); err != nil {
		t.Fatal(err)
	}
	loaded, err := WorkflowPolicy(log)
	if err != nil || loaded == nil || loaded.RunnerModel != policy.RunnerModel {
		t.Fatalf("load: %#v, %v", loaded, err)
	}
	if err = SetWorkflowPolicy(log, policy); err == nil {
		t.Fatal("second write unexpectedly succeeded")
	}
}
