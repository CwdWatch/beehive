package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestWindowUnknownAssistantOnForkMatchesFullContext(t *testing.T) {
	const fixture = `{"type":"session","id":"s","version":3,"cwd":"/tmp","timestamp":"2026-01-01T00:00:00Z"}
{"type":"model_change","id":"model","parentId":null,"provider":"real","modelId":"model"}
{"type":"message","id":"base","parentId":"model","message":{"role":"user","content":"base","timestamp":0}}
{"type":"message","id":"sibling","parentId":"base","message":{"role":"user","content":"other","timestamp":0}}
{"type":"branch_summary","id":"branch","parentId":"base","summary":"fork","fromId":"sibling","timestamp":"2026-01-01T00:00:00Z"}
{"type":"future_row","id":"unknown","parentId":"branch"}
{"type":"message","id":"invalid","parentId":"unknown","message":{"role":"assistant","provider":"wrong","model":"wrong","content":[]}}
{"type":"message","id":"leaf","parentId":"invalid","message":{"role":"user","content":"latest","timestamp":0}}
`
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	want := buildSessionContext(parseSessionEntries(fixture), nil)
	if b, _ := json.Marshal(want.Messages); len(want.Messages) != 3 {
		t.Fatalf("unexpected reference: %s", b)
	}
	for _, cached := range []bool{false, true} {
		window, err := openWindow(path)
		if err != nil || window == nil {
			t.Fatalf("cached=%v: window=%v err=%v", cached, window, err)
		}
		if window.ReadStats().CacheHit != cached {
			t.Fatalf("cached=%v: hit=%v", cached, window.ReadStats().CacheHit)
		}
		if got := window.Context(); !reflect.DeepEqual(got, want) {
			t.Errorf("cached=%v: got %+v; want %+v", cached, got, want)
		}
		if err := window.EnsureFullHistory(); err != nil {
			t.Fatal(err)
		}
		if got := window.Context(); !reflect.DeepEqual(got, want) {
			t.Errorf("full cached=%v: got %+v; want %+v", cached, got, want)
		}
	}
}
