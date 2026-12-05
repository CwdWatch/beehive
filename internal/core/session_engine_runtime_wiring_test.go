package core

import (
	"path/filepath"
	"testing"
)

func TestKernelProvisionerEnvironmentScopesSessionPaths(t *testing.T) {
	agentDir := t.TempDir()
	artifactDir := filepath.Join(t.TempDir(), "session-123")
	provisioner := NewIpythonKernelProvisioner(KernelProvisionerOptions{
		AgentDir:           agentDir,
		SessionArtifactDir: &artifactDir,
		WebsearchEnv:       map[string]string{"OPENAI_API_KEY": "resolved"},
	})
	for key, want := range map[string]string{
		"BEEHIVE_CODING_AGENT_DIR": agentDir,
		"RLM_SESSION_ID":           "session-123",
		"RLM_SESSION_DIR":          artifactDir,
		"RLM_HARNESS_STATE_DIR":    filepath.Join(artifactDir, HARNESS_STATE_DIR_NAME),
		"OPENAI_API_KEY":           "resolved",
	} {
		if got := provisioner.options.Env[key]; got != want {
			t.Errorf("environment %s = %q, want %q", key, got, want)
		}
	}

	unsaved := NewIpythonKernelProvisioner(KernelProvisionerOptions{AgentDir: agentDir})
	if got := unsaved.options.Env["RLM_SESSION_ID"]; got != "" {
		t.Fatalf("unsaved session RLM_SESSION_ID = %q, want empty", got)
	}
	if _, ok := unsaved.options.Env["RLM_SESSION_DIR"]; ok {
		t.Fatal("unsaved session must not inherit an RLM_SESSION_DIR")
	}
}
