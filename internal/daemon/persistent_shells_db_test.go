package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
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

func TestPersistentShellReceiptUpgrade(t *testing.T) {
	home := t.TempDir()
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.Exec(`DELETE FROM schema_migrations WHERE area='persistent_shells' AND version=2;
		ALTER TABLE persistent_shells DROP COLUMN notified;
		INSERT INTO persistent_shells(id,pid,start_id,command,started_at,session_id) VALUES
		('one',42,'proc:1','build','then','s'), ('other',42,'proc:2','build','later','t');`)
	if err != nil {
		t.Fatal(err)
	}
	m, err := core.OpenMailboxDB(d, "s")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"first", "again", "twice"} {
		err := m.Accept(&core.Input{ID: id, Kind: "inbox", Message: []byte(`{"notice":{"Class":"bash-done","Meta":{"pid":42,"command":"build"}}}`)})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := m.DeliverMany([]string{"first"}); err != nil {
		t.Fatal(err)
	}
	m.Close()
	copyHome := t.TempDir()
	if _, err := d.Exec(`VACUUM INTO ?`, filepath.Join(copyHome, db.FileName)); err != nil {
		t.Fatal(err)
	}
	d, err = db.OpenHome(copyHome)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := d.QueryRow(`SELECT sum(notified) FROM persistent_shells`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("got %d shell receipts, want one: %v", count, err)
	}
	m, err = core.OpenMailboxDB(d, "s")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if len(m.Pending()) != 0 {
		t.Fatal("duplicate notices restored after upgrade")
	}
}
