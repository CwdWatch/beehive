package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPersistentShellOutputTailAndUnknownShell(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, persistentShellHome)
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	const id = "shell-1"
	record := persistentShell{ID: id, PID: 99999999, StartID: "old", Command: "printf output", StartedAt: "2026-01-01T00:00:00Z", SessionID: "s1"}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(home, id+".json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(persistentShellFile(dir, id, "out"), []byte("one\ntwo\nthree\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	importShellFixture(t, dir)
	tail, err := PersistentShellOutputTail(dir, id, 2)
	if err != nil {
		t.Fatal(err)
	}
	if tail == nil || *tail != "two\nthree" {
		t.Fatalf("tail = %v", tail)
	}
	unknown, err := PersistentShellOutputTail(dir, "missing", 2)
	if err != nil || unknown != nil {
		t.Fatalf("unknown = %v, %v", unknown, err)
	}
}

func TestPersistentShellOutputTailRequiresOutputFile(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, persistentShellHome)
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	record := persistentShell{ID: "s", PID: 1, StartedAt: "2026-01-01T00:00:00Z"}
	data, _ := json.Marshal(record)
	if err := os.WriteFile(filepath.Join(home, "s.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	importShellFixture(t, dir)
	if _, err := PersistentShellOutputTail(dir, "s", 1); err == nil {
		t.Fatal("missing output file must be an error")
	}
}
