package daemon

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
	"path/filepath"
	"testing"
)

func TestChildUsageBootstrapsMissingSessionAndReloads(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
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

func TestChildUsageDurableAppendPreservesEmptyAndClearedLeaf(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	for _, cleared := range []bool{false, true} {
		name := "empty parent"
		if cleared {
			name = "cleared leaf"
		}
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "session.jsonl")
			data := `{"type":"session","id":"history","timestamp":"t","cwd":"/work"}` + "\n" +
				`{"type":"message","id":"","timestamp":"t","message":{"role":"assistant","usage":{"input":5,"totalTokens":5}}}` + "\n"
			transcripts, err := core.DefaultTranscripts()
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(data), "\n")
			if err := transcripts.Replace(context.Background(), core.SessionIDFromRef(path), lines[0], lines[1:]); err != nil {
				t.Fatal(err)
			}
			store, err := OpenSessionFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if cleared {
				if err := store.BranchTo(nil); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := store.AppendChildUsageOnce("report", "", Usage{Input: 3, TotalTokens: 3}, nil); err != nil {
				t.Fatal(err)
			}
			reopened, err := OpenSessionFile(path)
			if err != nil {
				t.Fatal(err)
			}
			entry, ok := reopened.Entry("report")
			if !ok || (entry.ParentID == nil) != cleared || (!cleared && *entry.ParentID != "") {
				t.Fatalf("reopened attribution parent = %v, cleared = %v", entry.ParentID, cleared)
			}
		})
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

// A stale session view must not insert a duplicate attribution row.
func TestChildUsageStaleViewDoesNotDuplicate(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	s := NewSessionFile("/work", nil, 0)
	s.Path = "history"
	target := s.AppendMessage(json.RawMessage(`{"role":"assistant","usage":{"input":5,"totalTokens":5}}`), "t")
	if err := s.Rewrite(); err != nil {
		t.Fatal(err)
	}
	stale, err := OpenSessionFile(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	child := Usage{Input: 3, TotalTokens: 3}
	if _, err := s.AppendChildUsageOnce("report", target, child, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := stale.AppendChildUsageOnce("report", target, child, nil); err == nil {
		t.Fatal("stale duplicate accepted")
	}
	loaded, err := OpenSessionFile(s.Path)
	if err != nil || len(loaded.Entries) != 2 {
		t.Fatalf("reloaded %v, %v", loaded, err)
	}
}
