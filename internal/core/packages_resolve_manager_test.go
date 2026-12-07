package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestCollectFilesFromPathsIncludesRegularFileEntries(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "custom.data")
	if err := os.WriteFile(file, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	got := collectFilesFromPaths([]string{file, filepath.Join(root, "missing")}, SkillsResource)
	if len(got) != 1 || got[0] != file {
		t.Fatalf("files=%v", got)
	}
}

func TestConfiguredSourcesProjectSettingsTakePrecedence(t *testing.T) {
	settings := NewInMemorySettingsManager(Settings{})
	settings.project.packages = []json.RawMessage{json.RawMessage(`{"source":"npm:example@2","skills":["skills/keep.md"]}`)}
	settings.global.packages = []json.RawMessage{json.RawMessage(`"npm:example@1"`)}
	manager := NewPackageManager(t.TempDir(), t.TempDir(), settings)
	got := manager.configuredSources()
	if len(got) != 1 || got[0].Source != "npm:example@2" || got[0].Scope != Project {
		t.Fatalf("configured sources = %#v", got)
	}
	filter := manager.packageFilter(got[0])
	if filter == nil || filter.Skills == nil || len(*filter.Skills) != 1 || (*filter.Skills)[0] != "skills/keep.md" {
		t.Fatalf("project filter = %#v", filter)
	}
}
