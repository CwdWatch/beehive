package core

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerateExportHtmlPreservesUnicodeAndHTMLInPayload(t *testing.T) {
	const content = "café 🐝 </script><b>& \u2028"
	prompt := content
	data := SessionExportData{
		Header:       json.RawMessage(`{"type":"session"}`),
		Entries:      []json.RawMessage{json.RawMessage(`{"message":"café 🐝 </script><b>&"}`)},
		SystemPrompt: &prompt,
	}
	html := GenerateExportHtml(data, ExportTheme{}, "{{SESSION_DATA}}", "", "", "", "")
	payload, err := base64.StdEncoding.DecodeString(html)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Entries []struct {
			Message string `json:"message"`
		} `json:"entries"`
		SystemPrompt string `json:"systemPrompt"`
	}
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatal(err)
	}
	if got.SystemPrompt != content || len(got.Entries) != 1 || got.Entries[0].Message != "café 🐝 </script><b>&" {
		t.Fatalf("payload content changed: %#v", got)
	}
}

func TestSessionDataFromFileMigratesAndSkipsDamagedTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	const body = `{"type":"session","version":2,"id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}
{"type":"message","id":"e1","parentId":null,"timestamp":"2026-01-01T00:00:01.000Z","message":{"role":"user","content":"hello"}}
{"type":"message","id":"interrupted`
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := SessionDataFromFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var header struct{ Version uint32 }
	if err := json.Unmarshal(data.Header, &header); err != nil {
		t.Fatal(err)
	}
	if header.Version != CurrentSessionVersion || len(data.Entries) != 1 || data.LeafID == nil || *data.LeafID != "e1" {
		t.Fatalf("unexpected migrated export: %#v", data)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != body {
		t.Fatalf("export modified source: %s (%v)", got, err)
	}
}

func TestSessionDataFromFileLeafUsesLastEntry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	body := `{"type":"session","version":3,"id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n" + `{"type":"message","id":"e1","message":{"role":"user","content":"hello"}}` + "\n" + `{"type":"future_entry","payload":"preserved"}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := SessionDataFromFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if data.LeafID != nil || len(data.Entries) != 2 {
		t.Fatalf("leaf must come from last entry, got %#v", data)
	}
}

func TestSessionDataFromFilePreservesOrderedWireEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	body := `{"type":"session","version":3,"id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n" + `{"type":"message","id":"e1","message":{"role":"user","content":"hello"}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := SessionDataFromFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data.Header) != `{"type":"session","version":3,"id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` || len(data.Entries) != 1 || data.LeafID == nil || *data.LeafID != "e1" {
		t.Fatalf("data: %#v", data)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"header":{"type":"session","version":3,"id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}`) {
		t.Fatalf("wire ordering: %s", raw)
	}
	if !strings.Contains(string(raw), `"entries":[{"type":"message","id":"e1","message":{"role":"user","content":"hello"}}]`) {
		t.Fatalf("entry wire ordering: %s", raw)
	}
}
