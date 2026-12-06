package cli

import (
	"os"
	"path/filepath"
	"testing"
)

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
