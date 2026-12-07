package core

import (
	"os"
	"path/filepath"
	"testing"
)

// Rust migrate removes queueMode with serde_json Map::remove, which swaps the last key.
func TestSettingsReopenMigratesQueueModeOnWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{"queueMode":"all","defaultProvider":"example","future":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	manager := CreateSettingsManager(dir, dir).Reopen()
	if err := manager.SetQuietStartup(true); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"future\": 1,\n  \"defaultProvider\": \"example\",\n  \"steeringMode\": \"all\",\n  \"quietStartup\": true\n}"
	if string(got) != want {
		t.Fatalf("settings = %s, want %s", got, want)
	}
	if manager.Reopen().GetSteeringMode() != QueueModeAll {
		t.Fatal("reopened steering mode differs")
	}
}
