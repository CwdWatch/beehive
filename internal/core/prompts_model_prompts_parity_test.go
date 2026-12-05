package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadModelPromptsUsesShippedFileFallback(t *testing.T) {
	dir := t.TempDir()
	selector := "test-provider/internal/glm-5.3-fast"
	got := LoadModelPrompts(&selector, dir)
	if len(got.Errors) != 0 {
		t.Fatalf("LoadModelPrompts errors: %v", got.Errors)
	}
	want := promptBashOverSubprocess[0].Body
	if got.Extras == nil || *got.Extras != want {
		t.Fatalf("extras = %v, want shipped prompt", got.Extras)
	}
}

func TestModelPromptRuleParserHandlesTomlCommentsAndGlobAlternatives(t *testing.T) {
	dir := t.TempDir()
	mapText := "[[rule]]\nmatch = [\n  \"unused#pattern\", # comment outside the string\n  \"{vendor/x-?,other}\",\n]\nfiles = [\"a.md\"]\n"
	if err := os.WriteFile(filepath.Join(dir, "model-prompts.toml"), []byte(mapText), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.md"), []byte("prompt body"), 0o600); err != nil {
		t.Fatal(err)
	}
	selector := "vendor/x-5"
	got := LoadModelPrompts(&selector, dir)
	if len(got.Errors) != 0 {
		t.Fatalf("LoadModelPrompts errors: %v", got.Errors)
	}
	if got.Extras == nil || *got.Extras != "prompt body" {
		t.Fatalf("extras = %v, want prompt body", got.Extras)
	}
}

func TestModelPromptFileSymlinkCannotEscapeAgentDir(t *testing.T) {
	root := t.TempDir()
	agentDir := filepath.Join(root, "agent")
	if err := os.Mkdir(agentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside.md")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(agentDir, "escape.md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	text := "[[rule]]\nmatch = [\"*\"]\nfiles = [\"escape.md\"]\n"
	if err := os.WriteFile(filepath.Join(agentDir, "model-prompts.toml"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	selector := "model"
	got := LoadModelPrompts(&selector, agentDir)
	if got.Extras != nil {
		t.Fatalf("escaped file content exposed: %q", *got.Extras)
	}
	rejected := false
	for _, message := range got.Errors {
		rejected = rejected || strings.Contains(message, "outside the agent directory")
	}
	if !rejected {
		t.Fatalf("errors = %v, want outside-directory rejection", got.Errors)
	}
}
