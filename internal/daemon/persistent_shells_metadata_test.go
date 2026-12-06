package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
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
	got, err := PersistentShellOutputTail(dir, shell.ID, 2)
	if err != nil || got == nil {
		t.Fatalf("missing tail: %v", err)
	}
	if *got != "new\nlast\r" {
		t.Fatalf("tail = %q", *got)
	}
}

func TestRegisteredPersistentShellsRequireRustRecordFields(t *testing.T) {
	home := filepath.Join(t.TempDir(), persistentShellHome)
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	records := map[string]string{
		"valid.json":     `{"id":"ok","pid":12,"startId":"start","command":"echo","startedAt":"2026-01-01T00:00:00Z","sessionId":"s","extra":true}`,
		"missing.json":   `{"id":"missing","pid":12,"startId":"start","command":"echo","startedAt":"2026-01-01T00:00:00Z"}`,
		"null.json":      `{"id":"null","pid":12,"startId":"start","command":"echo","startedAt":"2026-01-01T00:00:00Z","sessionId":null}`,
		"case.json":      `{"id":"case","pid":12,"startId":"start","command":"echo","startedAt":"2026-01-01T00:00:00Z","SessionId":"s"}`,
		"duplicate.json": `{"id":"a","id":"duplicate","pid":12,"startId":"start","command":"echo","startedAt":"2026-01-01T00:00:00Z","sessionId":"s"}`,
	}
	records["invalid-utf8.json"] = `{"id":"` + string([]byte{0xff}) + `","pid":12,"startId":"start","command":"echo","startedAt":"2026-01-01T00:00:00Z","sessionId":"s"}`
	for name, record := range records {
		if err := os.WriteFile(filepath.Join(home, name), []byte(record), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := registeredPersistentShells(filepath.Dir(home))
	want := []persistentShell{{ID: "ok", PID: 12, StartID: "start", Command: "echo", StartedAt: "2026-01-01T00:00:00Z", SessionID: "s"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("records = %#v, want %#v", got, want)
	}
}
