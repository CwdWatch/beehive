package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestWindowSnapshotRejectsMalformedSidecar(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	generation, err := generationForFile(file, path)
	if err != nil {
		t.Fatal(err)
	}
	original, err := json.Marshal(windowSnapshot{Version: windowSnapshotVersion, Generation: generation})
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(map[string]json.RawMessage){
		"missing metadata":      func(m map[string]json.RawMessage) { delete(m, "metadata") },
		"null metadata":         func(m map[string]json.RawMessage) { m["metadata"] = json.RawMessage(`null`) },
		"null metadata element": func(m map[string]json.RawMessage) { m["metadata"] = json.RawMessage(`[null]`) },
		"missing stats":         func(m map[string]json.RawMessage) { m["stats"] = json.RawMessage(`{}`) },
		"missing generation field": func(m map[string]json.RawMessage) {
			var g map[string]json.RawMessage
			_ = json.Unmarshal(m["generation"], &g)
			delete(g, "ino")
			m["generation"], _ = json.Marshal(g)
		},
		"unknown tier":          func(m map[string]json.RawMessage) { m["tier"] = json.RawMessage(`"unknown"`) },
		"short model tuple":     func(m map[string]json.RawMessage) { m["model"] = json.RawMessage(`["provider"]`) },
		"null required boolean": func(m map[string]json.RawMessage) { m["thinking_present"] = json.RawMessage(`null`) },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			var value map[string]json.RawMessage
			if err := json.Unmarshal(original, &value); err != nil {
				t.Fatal(err)
			}
			mutate(value)
			data, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cachePath(path), data, 0600); err != nil {
				t.Fatal(err)
			}
			evictLiveWindowSnapshot(path)
			if loadWindowSnapshot(path, file, &WindowReadStats{}) != nil {
				t.Fatal("malformed cache served")
			}
		})
	}
	if err := os.WriteFile(cachePath(path), original, 0600); err != nil {
		t.Fatal(err)
	}
	evictLiveWindowSnapshot(path)
	if loadWindowSnapshot(path, file, &WindowReadStats{}) == nil {
		t.Fatal("valid cache rejected")
	}
	evictLiveWindowSnapshot(path)
}

func TestWindowSnapshotNullFirstUserAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	generation, err := generationForFile(file, path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(windowSnapshot{Version: windowSnapshotVersion, Generation: generation})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachePath(path), data, 0600); err != nil {
		t.Fatal(err)
	}
	snapshot := loadWindowSnapshot(path, file, &WindowReadStats{})
	if snapshot == nil {
		t.Fatal("valid cache rejected")
	}
	var entry types.FileEntry
	if err := json.Unmarshal([]byte(`{"type":"message","id":"u","parentId":"p","message":{"role":"user","content":"hello","timestamp":1}}`), &entry); err != nil {
		t.Fatal(err)
	}
	updateWindowSnapshot(snapshot, entry)
	if string(snapshot.FirstUser) != `{"role":"user","content":"hello","timestamp":1}` {
		t.Fatalf("first user = %s", snapshot.FirstUser)
	}
}

func TestWindowSnapshotIgnoresUnknownCaseVariants(t *testing.T) {
	data := []byte(`{"version":9,"VERSION":8,"generation":{"mtime":-2,"MTIME":12},"stats":{"input":3,"INPUT":4}}`)
	var snapshot windowSnapshot
	if err := decodeWindowSnapshot(data, &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.Version != 9 || snapshot.Generation.MTime != -2 || snapshot.Stats.Input != 3 {
		t.Fatalf("unknown case variants changed snapshot: %+v", snapshot)
	}
}
