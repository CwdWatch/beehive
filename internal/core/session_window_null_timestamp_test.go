package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWindowRejectsNullMessageTimestampOutsideRetainedHistory(t *testing.T) {
	const fixture = `{"type":"session","id":"s","version":3,"cwd":"/tmp","timestamp":"2026-01-01T00:00:00Z"}
{"type":"message","id":"old","parentId":null,"message":{"role":"user","content":"invalid","timestamp":null}}
{"type":"message","id":"keep","parentId":"old","message":{"role":"user","content":"kept","timestamp":1}}
{"type":"compaction","id":"c","parentId":"keep","summary":"summary","firstKeptEntryId":"keep","tokensBefore":100}
`
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	window, err := openWindow(t, path)
	if err != nil {
		t.Fatal(err)
	}
	if window != nil {
		t.Fatal("malformed older message must fall back to full history")
	}
	entries, err := parseSessionJSONL([]byte(fixture))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 || !entries[1].Unknown || entries[2].Unknown || entries[2].ID != "keep" || entries[3].Unknown {
		t.Fatalf("full history lost valid rows or accepted malformed message: %+v", entries)
	}
}
