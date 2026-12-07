package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSavedListSummaryPreservesJSONText(t *testing.T) {
	dir := t.TempDir()
	sessions := filepath.Join(dir, "sessions")
	if err := os.MkdirAll(sessions, 0700); err != nil {
		t.Fatal(err)
	}
	fixture := `{"type":"session","id":"one","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/tmp"}` + "\n" +
		`{"type":"message","id":"m","timestamp":"2026-01-02T00:00:00.000Z","message":{"role":"user","content":"<tag>&\u2028\u2029 literal \\u2028"}}` + "\n"
	if err := os.WriteFile(filepath.Join(sessions, "one.jsonl"), []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}
	all := true
	got := string(marshalDaemonResponse(supervisor.HandleList(context.Background(), "cmd", "list", &all, nil, &sessions)))
	want := `"firstMessage":"<tag>&` + "\u2028\u2029" + ` literal \\u2028"`
	if !strings.Contains(got, want) {
		t.Fatalf("response = %s; want substring %s", got, want)
	}
}
