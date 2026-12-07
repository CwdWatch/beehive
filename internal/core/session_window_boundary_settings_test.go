package core

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestWindowBoundarySettingsMatchFullHistory(t *testing.T) {
	const fixture = `{"type":"session","id":"s","version":3,"cwd":"/tmp","timestamp":"2026-01-01T00:00:00Z"}
{"type":"model_change","id":"model","parentId":null,"provider":"openai","modelId":"old"}
{"type":"service_tier_change","id":"tier","parentId":"model","serviceTier":"priority"}
{"type":"thinking_level_change","id":"think","parentId":"tier","thinkingLevel":"high"}
{"type":"message","id":"keep","parentId":"think","message":{"role":"user","content":"kept","timestamp":1}}
{"type":"compaction","id":"c","parentId":"keep","summary":"summary","firstKeptEntryId":"keep","tokensBefore":100}
{"type":"service_tier_change","id":"reset","parentId":"c","serviceTier":null}
{"type":"message","id":"leaf","parentId":"reset","message":{"role":"user","content":"latest","timestamp":2}}
`
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	want := buildSessionContext(parseSessionEntries(fixture), nil)
	for _, phase := range []struct {
		name  string
		hit   bool
		evict bool
	}{{"cold", false, false}, {"memory", true, false}, {"disk", true, true}} {
		if phase.evict {
			evictLiveWindowSnapshot(path)
		}
		window, err := openWindow(path)
		if err != nil || window == nil {
			t.Fatalf("%s: window=%v err=%v", phase.name, window, err)
		}
		if window.ReadStats().CacheHit != phase.hit {
			t.Fatalf("%s: hit=%v", phase.name, window.ReadStats().CacheHit)
		}
		if got := window.Context(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v; want %+v", phase.name, got, want)
		}
		if !window.HasThinkingLevel() || !window.HasServiceTier() {
			t.Errorf("%s: setting presence lost", phase.name)
		}
		if err := window.EnsureFullHistory(); err != nil {
			t.Fatal(err)
		}
		if got := window.Context(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s full: got %+v; want %+v", phase.name, got, want)
		}
	}
}
