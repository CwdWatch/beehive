package daemon

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestChildUsageBootstrapsMissingSessionAndReloads(t *testing.T) {
	dir := t.TempDir()
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "new", "session.jsonl")
	target := store.AppendMessage(json.RawMessage(`{"role":"assistant","usage":{"input":5,"output":2,"cacheRead":0,"cacheWrite":0,"totalTokens":7,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}}}`), "t")
	child := Usage{Input: 3, TotalTokens: 3}
	result, err := store.AppendChildUsageOnce("report", target, child, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := Usage{Input: 8, Output: 2, TotalTokens: 7}
	if !result.Created || result.Usage != want {
		t.Fatalf("created = %+v, want %+v", result, want)
	}
	loaded, err := OpenSessionFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Entries) != 2 || loaded.Entries[1].Type != "child_usage_attributed" {
		t.Fatalf("reloaded entries = %+v, want one attribution", loaded.Entries)
	}
	result, err = loaded.AppendChildUsageOnce("report", target, child, nil)
	if err != nil || result.Created || result.Usage != want {
		t.Fatalf("retry = %+v, %v, want %+v", result, err, want)
	}
	reloaded, err := OpenSessionFile(store.Path)
	if err != nil || len(reloaded.Entries) != 2 {
		t.Fatalf("retry did not preserve one attribution: %v", err)
	}
}

func TestChildUsageInMemoryRetry(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	store.Path = ""
	target := store.AppendMessage(json.RawMessage(`{"role":"assistant","usage":{"input":5,"output":2,"cacheRead":0,"cacheWrite":0,"totalTokens":7,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}}}`), "t")
	child := Usage{Input: 3, TotalTokens: 3}
	want := Usage{Input: 8, Output: 2, TotalTokens: 7}
	first, err := store.AppendChildUsageOnce("report", target, child, nil)
	if err != nil || !first.Created || first.Usage != want {
		t.Fatalf("first = %+v, %v", first, err)
	}
	again, err := store.AppendChildUsageOnce("report", target, child, nil)
	if err != nil || again.Created || again.Usage != want || len(store.Entries) != 2 {
		t.Fatalf("retry = %+v, %v; entries=%d", again, err, len(store.Entries))
	}
}
