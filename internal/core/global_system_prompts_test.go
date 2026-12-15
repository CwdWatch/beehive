package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGlobalSystemPromptsInSession(t *testing.T) {
	cwd, home := t.TempDir(), t.TempDir()
	const opts = `{"globalSystemPrompts":[{"id":"one","title":"One","content":"First rule"},{"id":"two","title":"Two","content":"Second rule"}]}`
	if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte(opts), 0600); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(cwd, ConfigDirName)
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "settings.json"), []byte(`{"globalSystemPrompts":[{"id":"one","content":"Project rule"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	options := NewResourceLoaderOptions(cwd, home)
	options.AppendSystemPrompt = []string{"Existing supplement"}
	r, err := LoadResources(options)
	if err != nil {
		t.Fatal(err)
	}
	prompt, err := buildSessionPrompt(context.Background(), &SessionEngineConfig{AgentDir: home, CWD: cwd}, r, KernelSetup{}, McpSetup{}, ModelInfo{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	text := prompt.Effective()
	if !strings.Contains(text, "First rule\n\nSecond rule") || strings.Contains(text, "Project rule") || !strings.Contains(text, "Existing supplement") {
		t.Fatal("expected both global rules in order alongside the existing supplement, ignoring project overrides")
	}
}
