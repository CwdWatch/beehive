package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

func TestImportHarnessIdempotent(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "session-artifacts", "parent", "sub-child", "child", "harness")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(dir, "harness_state.json")
	data := `{"entries":{"memory":{"m":{"id":"m","updated_at":"now"}}},"refinements":[{"id":"r"}]}`
	if err := os.WriteFile(original, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a crash after committing rows but before moving the source file.
	if _, err := d.Exec(`INSERT INTO harness_entries(scope,kind,id,payload,updated_at) VALUES(?,?,?,?,?)`, "local:child", "memory", "m", `{"id":"m","updated_at":"now"}`, "now"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO harness_refinements(scope,seq,id,payload) VALUES(?,?,?,?)`, "local:child", 0, "r", `{"id":"r"}`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := importHarness(context.Background(), home, d); err != nil {
			t.Fatal(err)
		}
	}
	var entries, events int
	if err := d.QueryRow(`SELECT count(*) FROM harness_entries WHERE scope='local:child'`).Scan(&entries); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT count(*) FROM harness_refinements WHERE scope='local:child'`).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if entries != 1 || events != 1 {
		t.Fatalf("entries=%d events=%d", entries, events)
	}
	rel, _ := filepath.Rel(home, original)
	if _, err := os.Stat(filepath.Join(db.LegacyDir(home, "harness"), rel)); err != nil {
		t.Fatal(err)
	}
}
