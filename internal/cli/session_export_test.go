package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExportSessionWritesStandaloneViewer(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	input := filepath.Join(dir, "saved", "example.jsonl")
	if err := os.Mkdir(filepath.Dir(input), 0700); err != nil {
		t.Fatal(err)
	}
	const session = `{"type":"session","version":3,"id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/tmp"}
{"type":"message","id":"m1","parentId":null,"timestamp":"2026-01-01T00:00:01.000Z","message":{"role":"user","content":"hello"}}
`
	if err := os.WriteFile(input, []byte(session), 0600); err != nil {
		t.Fatal(err)
	}
	if code := RunSessionExport([]string{input}); code != 0 {
		t.Fatalf("export exit code: %d", code)
	}
	html, err := os.ReadFile("beehive-session-example.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(html), "marked v15.0.4") {
		t.Fatal("export did not include the bundled viewer")
	}
}
