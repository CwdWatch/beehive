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

func TestWindowCompactionBillingPartitionsAtHydration(t *testing.T) {
	const fixture = `{"type":"session","id":"s","version":3,"cwd":"/tmp","timestamp":"2026-01-01T00:00:00Z"}
{"type":"message","id":"old","parentId":null,"message":{"role":"user","content":"old","timestamp":1}}
{"type":"compaction","id":"c1","parentId":"old","summary":"old summary","firstKeptEntryId":"old","tokensBefore":100,"usage":{"input":11,"output":2,"cacheRead":0,"cacheWrite":0,"totalTokens":13,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0.25}}}
{"type":"message","id":"keep","parentId":"c1","message":{"role":"user","content":"kept","timestamp":2}}
{"type":"compaction","id":"c2","parentId":"keep","summary":"new summary","firstKeptEntryId":"keep","tokensBefore":100,"usage":{"input":17,"output":3,"cacheRead":0,"cacheWrite":0,"totalTokens":20,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0.5}}}
`
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []struct {
		name       string
		hit, evict bool
	}{{"cold", false, false}, {"memory", true, false}, {"disk", true, true}} {
		if phase.evict {
			evictLiveWindowSnapshot(path)
		}
		window, err := openWindow(path)
		if err != nil || window == nil {
			t.Fatalf("%s: window=%v err=%v", phase.name, window, err)
		}
		if window.ReadStats().CacheHit != phase.hit {
			t.Fatalf("%s: cache hit=%v", phase.name, window.ReadStats().CacheHit)
		}
		if got := window.OlderPathStats(); got.Input != 11 || got.Output != 2 || got.Cost != 0.25 {
			t.Fatalf("%s: older billing = %+v", phase.name, got)
		}
		count := func() (uint64, uint64, float64) {
			t.Helper()
			var input, output uint64
			var cost float64
			for _, entry := range window.Entries() {
				if row := BilledFileEntry([]byte(serializeSessionEntry(entry))); row != nil {
					input += row.Usage.Input
					output += row.Usage.Output
					cost += float64(row.Usage.Cost.Total)
				}
			}
			return input, output, cost
		}
		input, output, cost := count()
		if input != 17 || output != 3 || cost != 0.5 {
			t.Fatalf("%s: retained billing = %d %d %v", phase.name, input, output, cost)
		}
		if err := window.EnsureFullHistory(); err != nil {
			t.Fatal(err)
		}
		input, output, cost = count()
		if input != 28 || output != 5 || cost != 0.75 {
			t.Fatalf("%s: hydrated billing = %d %d %v", phase.name, input, output, cost)
		}
	}
}
