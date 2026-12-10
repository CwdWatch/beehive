package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPersistentShellDurationUsesStoredTimestampFormat(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, persistentShellHome), 0700); err != nil {
		t.Fatal(err)
	}
	shell := persistentShell{ID: "finished", PID: 2147483647, StartID: "fixture", Command: "fixture", StartedAt: "2026-01-01 00:00:00.500", SessionID: "s"}
	raw, err := json.Marshal(shell)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(persistentShellFile(dir, shell.ID, "json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	rc := persistentShellFile(dir, shell.ID, "rc")
	if err := os.WriteFile(rc, []byte("0"), 0600); err != nil {
		t.Fatal(err)
	}
	end := time.Date(2026, time.January, 1, 0, 0, 2, 0, time.UTC)
	if err := os.Chtimes(rc, end, end); err != nil {
		t.Fatal(err)
	}
	importShellFixture(t, dir)
	rows := PersistentShellRows(dir)
	if len(rows) != 1 {
		t.Fatalf("unexpected shell rows: %#v", rows)
	}
	row := rows[0].(map[string]any)
	if row["status"] != "finished" || row["durationMs"] != uint64(1500) {
		t.Fatalf("duration projection = %#v", row)
	}
}

func TestPersistentShellOutputTailNormalizesCRLF(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, persistentShellHome), 0700); err != nil {
		t.Fatal(err)
	}
	shell := persistentShell{ID: "tail", PID: 12, StartID: "fixture", Command: "fixture", StartedAt: "2026-01-01T00:00:00Z", SessionID: "s"}
	raw, err := json.Marshal(shell)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(persistentShellFile(dir, shell.ID, "json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(persistentShellFile(dir, shell.ID, "out"), []byte("old\r\nnew\r\nlast\r"), 0600); err != nil {
		t.Fatal(err)
	}
	importShellFixture(t, dir)
	got, err := PersistentShellOutputTail(dir, shell.ID, 2)
	if err != nil || got == nil {
		t.Fatalf("missing tail: %v", err)
	}
	if *got != "new\nlast\r" {
		t.Fatalf("tail = %q", *got)
	}
}
