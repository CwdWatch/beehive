package daemon

import (
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestConfiguredChildThinkingOverridesRequestAndParent(t *testing.T) {
	log := filepath.Join(t.TempDir(), "sessions", "root.jsonl")
	configured := core.ThinkingLevelSetting("medium")
	if _, err := core.SetSubagentEffort(log, &configured); err != nil {
		t.Fatal(err)
	}
	sessionFile := log
	policy, err := (&SupervisorChildSessions{}).childPolicy(ParentIdentity{
		SessionFile: &sessionFile,
	})
	if err != nil {
		t.Fatal(err)
	}
	requested, inherited := "high", "low"
	got, err := resolveThinking(policy.ConfiguredThinking, &requested, &inherited)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || *got != string(configured) {
		t.Fatalf("resolved thinking = %v, want %q", got, configured)
	}
}
