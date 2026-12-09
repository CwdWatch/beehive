package cli

import (
	"os"
	"path/filepath"
	"testing"
)

type captureCwdRuntime struct{ options RunOptions }

func (r *captureCwdRuntime) Run(options RunOptions) (int, error) { r.options = options; return 0, nil }

func TestHeadlessCwdScopesSettingsAndSessionDirectory(t *testing.T) {
	root := t.TempDir()
	agent := filepath.Join(root, "agent")
	work := filepath.Join(root, "work")
	for _, dir := range []string{agent, filepath.Join(work, ".beehive")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"sessionDir":"global"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, ".beehive", "settings.json"), []byte(`{"sessionDir":"project"}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvAgentDir, agent)
	t.Setenv(EnvSessionDir, "")
	t.Setenv(EnvLegacySessionDir, "")
	t.Setenv("BEEHIVE_OFFLINE", "0")
	t.Chdir(root)
	runtime := &captureCwdRuntime{}
	if _, err := mainImplWithRuntime([]string{"--mode", "rpc", "--cwd", "work"}, runtime); err != nil {
		t.Fatal(err)
	}
	got := runtime.options
	if got.Config.Cwd != work || !got.Session.CwdFromFlag || got.Session.SessionDir == nil || *got.Session.SessionDir != "global" {
		t.Fatalf("cwd routing: %+v, session: %+v", got.Config, got.Session)
	}
}
