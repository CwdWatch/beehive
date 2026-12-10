package core

import (
	"encoding/json"
	"path/filepath"
	"sync"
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
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", root)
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
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	log := filepath.Join(home, "sessions", "root.jsonl")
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
func TestSubagentPolicyConcurrentUpdates(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	log := filepath.Join(home, "sessions", "root.jsonl")
	effort := ThinkingLevelSetting("low")
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, err := SetSubagentModelSelectors(log, []string{"provider/model"})
		errs <- err
	}()
	go func() { defer wg.Done(); _, err := SetSubagentEffort(log, &effort); errs <- err }()
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := LoadSessionSubagentPolicy(log)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.AllowedModels) != 1 || got.AllowedModels[0] != "provider/model" || got.Effort == nil || *got.Effort != effort {
		t.Fatalf("lost update: %#v", got)
	}
}
