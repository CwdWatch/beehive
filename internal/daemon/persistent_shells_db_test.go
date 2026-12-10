package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

func importShellFixture(t *testing.T, home string) {
	t.Helper()
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := importPersistentShells(context.Background(), home, d); err != nil {
		t.Fatal(err)
	}
}

func TestPersistentShellImportIdempotent(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, persistentShellHome)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const record = `{"id":"one","pid":42,"startId":"start","command":"echo","startedAt":"2026-01-01T00:00:00Z","sessionId":"session"}`
	if err := os.WriteFile(filepath.Join(dir, "one.json"), []byte(record), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "one.rc"), []byte("7"), 0600); err != nil {
		t.Fatal(err)
	}
	importShellFixture(t, home)
	importShellFixture(t, home)
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	var count, code int
	if err := d.QueryRow(`SELECT count(*), exit_code FROM persistent_shells`).Scan(&count, &code); err != nil {
		t.Fatal(err)
	}
	if count != 1 || code != 7 {
		t.Fatalf("count=%d code=%d", count, code)
	}
	for _, name := range []string{"one.json", "one.rc"} {
		if _, err := os.Stat(filepath.Join(db.LegacyDir(home, "persistent_shells"), name)); err != nil {
			t.Fatal(err)
		}
	}
}
