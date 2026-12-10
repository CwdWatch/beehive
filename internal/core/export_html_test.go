package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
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

func TestSessionDataFromFileReadsTranscript(t *testing.T) {
	home := t.TempDir()
	store, err := TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	header := `{"type":"session","version":3,"id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}`
	line := `{"type":"message","id":"e1","message":{"role":"user","content":"hello"}}`
	if err := store.Create(ctx, "s", header); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(ctx, "s", line); err != nil {
		t.Fatal(err)
	}
	data, err := SessionDataFromFile(home, "/old/123_s.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if string(data.Header) != header || len(data.Entries) != 1 || string(data.Entries[0]) != line || data.LeafID == nil || *data.LeafID != "e1" {
		t.Fatalf("data: %#v", data)
	}
}
