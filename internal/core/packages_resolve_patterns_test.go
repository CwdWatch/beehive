package core

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestPackageResourcePatternsPreserveIncludeExcludeAndForceOrder(t *testing.T) {
	root := t.TempDir()
	skill := filepath.Join(root, "skills", "demo", "SKILL.md")
	prompt := filepath.Join(root, "prompts", "hello.md")
	for _, p := range []string{skill, prompt} {
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if !matchesAnyPattern(skill, []string{"demo"}, root) || !matchesAnyPattern(skill, []string{"skills/**/SKILL.md"}, root) {
		t.Fatal("skill patterns must match its basename and relative path")
	}
	paths := []string{skill, prompt}
	got := applyPatterns(paths, []string{"prompts/*", "+skills/demo/SKILL.md", "-prompts/hello.md"}, root)
	if !reflect.DeepEqual(got, []string{skill}) {
		t.Fatalf("applyPatterns()=%v, want only forced-in skill", got)
	}
	if isEnabledByOverrides(skill, []string{"!skills/**", "+skills/demo/SKILL.md", "-skills/demo/SKILL.md"}, root) {
		t.Fatal("force-exclude must be applied after force-include")
	}
}
