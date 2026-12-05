package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAutoDiscoveryAppliesWebsearchCredentialGate(t *testing.T) {
	root := t.TempDir()
	bundled := filepath.Join(root, "bundled")
	path := filepath.Join(bundled, "websearch", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("---\nname: Web Search\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	settings := NewInMemorySettingsManager(Settings{})
	disabled := false
	settings.ApplyOverrides(Settings{bundledSkills: &BundledSkillsSettings{Websearch: &disabled}})
	manager := NewPackageManagerWithOptions(PackageManagerOptions{CWD: root, AgentDir: filepath.Join(root, "agent"), Settings: settings, BundledSkillsDir: BundledSkillsDir{Directory: bundled}})
	var accumulator ResourceAccumulator
	manager.addAutoDiscoveredPackageResources(&accumulator)
	resolved := ToResolvedPaths(accumulator)
	for _, resource := range resolved.Skills {
		if resource.Path == path {
			if resource.DisabledBy == nil || *resource.DisabledBy != DisabledByWebSearchOff {
				t.Fatalf("disabled reason: %#v", resource.DisabledBy)
			}
			return
		}
	}
	t.Fatalf("bundled skill not found; diagnostics=%#v", resolved.Diagnostics)
}
