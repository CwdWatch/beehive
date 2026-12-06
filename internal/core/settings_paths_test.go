package core

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestProjectSettingsEscapeReportsResolvedRoot(t *testing.T) {
	dir := t.TempDir()
	project := filepath.Join(dir, "project")
	if err := os.MkdirAll(filepath.Join(project, ConfigDirName), 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(project, alias); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(dir, "outside.json")
	if err := os.WriteFile(outside, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(project, ConfigDirName, "settings.json")); err != nil {
		t.Fatal(err)
	}
	storage := NewFileSettingsStorage(alias, filepath.Join(dir, "agent"))
	_, err := storage.Read(SettingsScopeProject)
	root, resolveErr := filepath.EvalSymlinks(project)
	if resolveErr != nil {
		t.Fatal(resolveErr)
	}
	want := fmt.Sprintf("Project settings path %s resolves outside the project root %s", storage.ProjectPath, root)
	if err == nil || err.Error() != want {
		t.Fatalf("got %v; want %s", err, want)
	}
}
