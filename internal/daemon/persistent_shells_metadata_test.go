package daemon

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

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
