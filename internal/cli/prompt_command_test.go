package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPromptBreakdownUsesGlobalMCPServers(t *testing.T) {
	cwd, agentDir := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(cwd, ".beehive"), 0700); err != nil {
		t.Fatal(err)
	}
	global := `{"mcpServers":{"globalfixture":{"type":"stdio","command":"unused"},"disabledfixture":{"type":"stdio","command":"unused","enabled":false}}}`
	project := `{"mcpServers":{"projectfixture":{"type":"stdio","command":"unused"}}}`
	for path, content := range map[string]string{filepath.Join(agentDir, "settings.json"): global, filepath.Join(cwd, ".beehive", "settings.json"): project} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	breakdown, _, err := AssemblePromptBreakdown(cwd, nil, agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(breakdown.Assembled, "Enabled generic MCP servers: `globalfixture`.") || strings.Contains(breakdown.Assembled, "projectfixture") || strings.Contains(breakdown.Assembled, "disabledfixture") {
		t.Fatalf("unexpected generic MCP prompt: %s", breakdown.Assembled)
	}
}

func TestPromptBreakdownUsesDiscoveredSystemPrompt(t *testing.T) {
	cwd := t.TempDir()
	agentDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(agentDir, "SYSTEM.md"), []byte("custom prompt"), 0600); err != nil {
		t.Fatal(err)
	}
	breakdown, _, err := AssemblePromptBreakdown(cwd, nil, agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(breakdown.Segments) == 0 || breakdown.Segments[0].Name != "custom" || breakdown.Segments[0].Text != "custom prompt" {
		t.Fatalf("custom system prompt not used: %#v", breakdown.Segments)
	}
}
