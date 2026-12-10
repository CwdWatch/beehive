package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

func TestImportSessionCaches(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "project")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"one.window-cache.json", "one.info-cache.json", "one.jsonl"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := importSessionCaches(context.Background(), home, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"one.window-cache.json", "one.info-cache.json"} {
		data, err := os.ReadFile(filepath.Join(db.LegacyDir(home, "session_caches"), "sessions", "project", name))
		if err != nil || string(data) != name {
			t.Fatalf("%s: %q, %v", name, data, err)
		}
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("source %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "one.jsonl")); err != nil {
		t.Fatal(err)
	}
}
