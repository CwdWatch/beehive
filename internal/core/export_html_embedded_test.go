package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExportSessionToHTMLUsesBundledAssetsAndOutputSemantics(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	data := SessionExportData{Header: json.RawMessage(`{"type":"session","id":"s"}`), Entries: []json.RawMessage{}, Tools: []json.RawMessage{}}
	name, err := ExportSessionToHTML(data, "/sessions/example.jsonl", nil)
	if err != nil {
		t.Fatal(err)
	}
	if name != "beehive-session-example.html" {
		t.Fatalf("default output name: %q", name)
	}
	html, err := os.ReadFile(filepath.Join(work, name))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Session Export", "marked v15.0.4", "Highlight.js v11.9.0"} {
		if !strings.Contains(string(html), want) {
			t.Errorf("generated HTML missing %q", want)
		}
	}
	if strings.Contains(string(html), "{{CSS}}") || strings.Contains(string(html), "{{SESSION_DATA}}") {
		t.Fatal("generated HTML contains unexpanded template placeholders")
	}
	explicit := filepath.Join(work, "chosen.html")
	name, err = ExportSessionToHTML(data, "/sessions/example.jsonl", &explicit)
	if err != nil {
		t.Fatal(err)
	}
	if name != explicit {
		t.Fatalf("explicit output path: got %q, want %q", name, explicit)
	}
}
