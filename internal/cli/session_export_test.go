package cli

import (
	"context"

	"encoding/base64"
	"encoding/json"
	"github.com/csmoke66/beehive/internal/core"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func seedExportTranscript(t *testing.T, home, body string) {
	t.Helper()
	t.Setenv(EnvAgentDir, home)
	store, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(body), "\n")
	if err := store.Create(context.Background(), "s", lines[0]); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(context.Background(), "s", lines[1:]...); err != nil {
		t.Fatal(err)
	}
}

func TestExportSessionWritesStandaloneViewer(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	input := "s"
	const session = `{"type":"session","version":3,"id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/tmp"}
{"type":"message","id":"m1","parentId":null,"timestamp":"2026-01-01T00:00:01.000Z","message":{"role":"user","content":"hello"}}
`
	seedExportTranscript(t, dir, session)
	if code := RunSessionExport([]string{input}); code != 0 {
		t.Fatalf("export exit code: %d", code)
	}
	html, err := os.ReadFile("beehive-session-s.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(html), "marked v15.0.4") {
		t.Fatal("export did not include the bundled viewer")
	}
}

func TestExportSessionIncludesAllBranchesAndMetadata(t *testing.T) {
	dir := t.TempDir()
	input := "s"
	output := filepath.Join(dir, "export.html")
	const session = `{"type":"session","version":3,"id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}
{"type":"message","id":"root","parentId":null,"timestamp":"2026-01-01T00:00:01.000Z","message":{"role":"user","content":"hello"}}
{"type":"message","id":"old","parentId":"root","timestamp":"2026-01-01T00:00:02.000Z","message":{"role":"user","content":"old branch"}}
{"type":"message","id":"new","parentId":"root","timestamp":"2026-01-01T00:00:03.000Z","message":{"role":"user","content":"new branch"}}
{"type":"session_info","id":"info","parentId":"new","timestamp":"2026-01-01T00:00:04.000Z","name":"Named session"}
`
	seedExportTranscript(t, dir, session)
	if got, err := ExportSession(input, &output); err != nil || got != output {
		t.Fatalf("export: %q, %v", got, err)
	}
	html, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	_, blob, ok := strings.Cut(string(html), `session-data" type="application/json">`)
	if !ok {
		t.Fatal("missing session data")
	}
	blob, _, ok = strings.Cut(blob, "<")
	if !ok {
		t.Fatal("missing session data end")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(blob))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	const expected = `{"header":{"type":"session","version":3,"id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"},"entries":[{"type":"message","id":"root","parentId":null,"timestamp":"2026-01-01T00:00:01.000Z","message":{"role":"user","content":"hello"}},{"type":"message","id":"old","parentId":"root","timestamp":"2026-01-01T00:00:02.000Z","message":{"role":"user","content":"old branch"}},{"type":"message","id":"new","parentId":"root","timestamp":"2026-01-01T00:00:03.000Z","message":{"role":"user","content":"new branch"}},{"type":"session_info","id":"info","parentId":"new","timestamp":"2026-01-01T00:00:04.000Z","name":"Named session"}],"leafId":"info"}`
	var want map[string]any
	if err := json.Unmarshal([]byte(expected), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("export data: %s", raw)
	}
}

func TestExportSessionWriteErrorMatchesRust(t *testing.T) {
	dir := t.TempDir()
	input := "s"
	seedExportTranscript(t, dir, `{"type":"session","version":3,"id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/tmp"}`)

	_, err := ExportSession(input, &dir)
	if err == nil || err.Error() != "Is a directory (os error 21)" {
		t.Fatalf("write error: %v", err)
	}
}
