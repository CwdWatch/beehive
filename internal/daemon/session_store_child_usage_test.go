package daemon

import (
	"encoding/json"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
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

func TestChildUsageDurableAppendPreservesEmptyAndClearedLeaf(t *testing.T) {
	for _, cleared := range []bool{false, true} {
		name := "empty parent"
		if cleared {
			name = "cleared leaf"
		}
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "session.jsonl")
			data := `{"type":"session","id":"history","timestamp":"t","cwd":"/work"}` + "\n" +
				`{"type":"message","id":"","timestamp":"t","message":{"role":"assistant","usage":{"input":5,"totalTokens":5}}}` + "\n"
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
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

// Limit writes to a local fixture so the initial journal fits without the
// attribution but not with it. A failed bootstrap must not publish a prefix.
func TestChildUsageBootstrapFailureDoesNotPublishPrefix(t *testing.T) {
	if os.Getenv("BEEHIVE_TEST_CHILD_USAGE_LIMIT") == "1" {
		dir := os.Getenv("BEEHIVE_TEST_CHILD_USAGE_DIR")
		store := NewSessionFile(dir, nil, 0)
		store.Path = filepath.Join(dir, "session.jsonl")
		target := store.AppendMessage(json.RawMessage(`{"role":"assistant","usage":{"input":5,"totalTokens":5}}`), "t")
		header, err := SessionHeaderLine(store.Header)
		if err != nil {
			t.Fatal(err)
		}
		line, err := marshalSessionLine(store.Entries[0])
		if err != nil {
			t.Fatal(err)
		}
		var limit syscall.Rlimit
		if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
			t.Fatal(err)
		}
		original := limit
		limit.Cur = uint64(len(header) + len(line) + 2)
		signal.Ignore(syscall.SIGXFSZ)
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
			t.Fatal(err)
		}
		child := Usage{Input: 3, TotalTokens: 3}
		_, err = store.AppendChildUsageOnce("report", target, child, nil)
		if err == nil {
			t.Fatal("expected fixture write failure")
		}
		if _, statErr := os.Stat(store.Path); !os.IsNotExist(statErr) {
			t.Fatalf("partial bootstrap published: %v", statErr)
		}
		if len(store.Entries) != 1 {
			t.Fatalf("failed bootstrap mutated entries: %d", len(store.Entries))
		}
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &original); err != nil {
			t.Fatal(err)
		}
		result, err := store.AppendChildUsageOnce("report", target, child, nil)
		if err != nil || !result.Created {
			t.Fatalf("retry: %+v, %v", result, err)
		}
		loaded, err := OpenSessionFile(store.Path)
		if err != nil || len(loaded.Entries) != 2 {
			t.Fatalf("reload: %+v, %v", loaded, err)
		}
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestChildUsageBootstrapFailureDoesNotPublishPrefix$")
	cmd.Env = append(os.Environ(), "BEEHIVE_TEST_CHILD_USAGE_LIMIT=1", "BEEHIVE_TEST_CHILD_USAGE_DIR="+t.TempDir())
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v\n%s", err, output)
	}
}
