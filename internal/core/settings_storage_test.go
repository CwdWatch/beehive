package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInMemorySettingsStorageNilUpdatePreservesDocument(t *testing.T) {
	storage := &InMemorySettingsStorage{}
	content := `{"pluginSetting":{"unknown":1}}`
	if err := storage.WithLock(SettingsScopeGlobal, func(*string) *string { return &content }); err != nil {
		t.Fatal(err)
	}
	if err := storage.WithLock(SettingsScopeGlobal, func(*string) *string { return nil }); err != nil {
		t.Fatal(err)
	}
	got, err := storage.Read(SettingsScopeGlobal)
	if err != nil || got == nil || *got != content {
		t.Fatalf("nil update changed document: got=%v err=%v", got, err)
	}
}

func TestFileSettingsStorageRejectsOversizedProjectBeforeUpdate(t *testing.T) {
	root := t.TempDir()
	storage := NewFileSettingsStorage(root, filepath.Join(root, "agent"))
	if err := os.MkdirAll(filepath.Dir(storage.ProjectPath), 0700); err != nil {
		t.Fatal(err)
	}
	original := strings.Repeat(" ", maxProjectSettingsBytes+1)
	if err := os.WriteFile(storage.ProjectPath, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	called := false
	err := storage.WithLock(SettingsScopeProject, func(*string) *string {
		called = true
		replacement := `{}`
		return &replacement
	})
	if err == nil || called {
		t.Fatalf("oversized project update: err=%v callback called=%v", err, called)
	}
	got, err := os.ReadFile(storage.ProjectPath)
	if err != nil || string(got) != original {
		t.Fatalf("oversized project document changed: err=%v", err)
	}
}
