package core

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestWindowOlderPathStatsColdAndCached(t *testing.T) {
	const fixture = `{"type":"session","id":"s","version":3,"cwd":"/tmp","timestamp":"2026-01-01T00:00:00Z"}
{"type":"message","id":"a","parentId":null,"message":{"role":"assistant","provider":"p","model":"m","content":[{"type":"toolCall"},{"type":"toolCall"}],"usage":{"input":10,"output":2,"cost":{"total":0.5}}}}
{"type":"message","id":"u","parentId":"a","message":{"role":"user","content":"old"}}
{"type":"message","id":"sibling","parentId":"a","message":{"role":"user","content":"other"}}
{"type":"message","id":"r","parentId":"u","message":{"role":"toolResult","content":"result"}}
{"type":"message","id":"keep","parentId":"r","message":{"role":"user","content":"kept"}}
{"type":"compaction","id":"c","parentId":"keep","summary":"summary","firstKeptEntryId":"keep","tokensBefore":100}
{"type":"child_usage_attributed","id":"attr","parentId":"c","targetId":"a","aggregateUsage":{"input":20,"output":3,"cacheRead":4,"cacheWrite":5,"cost":{"total":0.75}}}
{"type":"child_usage_attributed","id":"bad","parentId":"attr","targetId":"a","aggregateUsage":null}
{"type":"message","id":"leaf","parentId":"bad","message":{"role":"user","content":"latest"}}
`
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	want := WindowStats{TotalMessages: 3, UserMessages: 1, AssistantMessages: 1, ToolResults: 1, ToolCalls: 2, Input: 20, Output: 3, CacheRead: 4, CacheWrite: 5, Cost: 0.75, DisplayRows: map[string]uint64{"assistant": 1, "user": 1, "toolResult": 1}}
	for _, cached := range []bool{false, true} {
		window, err := openWindow(path)
		if err != nil || window == nil {
			t.Fatalf("cached=%v: window=%v err=%v", cached, window, err)
		}
		if window.ReadStats().CacheHit != cached {
			t.Fatalf("cached=%v: cache hit=%v", cached, window.ReadStats().CacheHit)
		}
		if got := *window.OlderPathStats(); !reflect.DeepEqual(got, want) {
			t.Errorf("cached=%v: got %+v, want %+v", cached, got, want)
		}
	}
}

func TestWindowOlderUsageUsesExactFieldNames(t *testing.T) {
	const fixture = `{"type":"session","id":"s","version":3,"cwd":"/tmp","timestamp":"2026-01-01T00:00:00Z"}
{"type":"message","id":"a","parentId":null,"message":{"role":"assistant","provider":"p","model":"m","content":[],"usage":{"Input":10,"output":2,"cacheRead":3,"CacheWrite":4,"cost":{"Total":5}}}}
{"type":"message","id":"keep","parentId":"a","message":{"role":"user","content":"kept"}}
{"type":"compaction","id":"c","parentId":"keep","summary":"summary","firstKeptEntryId":"keep","tokensBefore":100}
`
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	want := WindowStats{TotalMessages: 1, AssistantMessages: 1, Output: 2, CacheRead: 3, DisplayRows: map[string]uint64{"assistant": 1}}
	for _, cached := range []bool{false, true} {
		window, err := openWindow(path)
		if err != nil || window == nil {
			t.Fatalf("cached=%v: window=%v err=%v", cached, window, err)
		}
		if window.ReadStats().CacheHit != cached {
			t.Fatalf("cached=%v: cache hit=%v", cached, window.ReadStats().CacheHit)
		}
		if got := *window.OlderPathStats(); !reflect.DeepEqual(got, want) {
			t.Errorf("cached=%v: got %+v, want %+v", cached, got, want)
		}
	}
}
