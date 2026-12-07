package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSettingsClearPreservesRustDocumentOrder(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{"enabledModels":["fixture"],"defaultProvider":"example","future":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	manager := CreateSettingsManager(dir, dir)
	if err := manager.SetEnabledModels(nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"future\": 1,\n  \"defaultProvider\": \"example\"\n}"
	if string(got) != want {
		t.Fatalf("settings = %s, want %s", got, want)
	}
}
