package daemon

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSnapshotRejectsNegativeZeroOffset(t *testing.T) {
	dir := t.TempDir()
	oldPath := filepath.Join(dir, "old.jsonl")
	if err := os.WriteFile(oldPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	id, files, _ := snapshotSessionFiles(dir, nil)
	rosterSnapshots.Lock()
	rosterSnapshots.entries[id] = rosterSnapshot{dir: dir, files: files, last: time.Now()}
	rosterSnapshots.Unlock()
	t.Cleanup(func() {
		rosterSnapshots.Lock()
		delete(rosterSnapshots.entries, id)
		rosterSnapshots.Unlock()
	})
	newPath := filepath.Join(dir, "new.jsonl")
	if err := os.WriteFile(newPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	cursor := "snapshot:" + id + ":-0"
	_, got, offset := snapshotSessionFiles(dir, &cursor)
	if len(got) != 2 || offset != 0 {
		t.Fatalf("invalid offset must restart discovery: files=%v offset=%d", got, offset)
	}
}

func TestSnapshotExcludesDotfileWithoutExtension(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{".jsonl", "valid.jsonl"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	_, files, _ := snapshotSessionFiles(dir, nil)
	if len(files) != 1 || files[0] != filepath.Join(dir, "valid.jsonl") {
		t.Fatalf("unexpected snapshot files: %v", files)
	}
}

func TestSavedSessionScanRejectsInvalidUTF8Header(t *testing.T) {
	dir := t.TempDir()
	header := []byte("{\"type\":\"session\",\"id\":\"corrupt\",\"timestamp\":\"2026-01-01T00:00:00.000Z\",\"cwd\":\"/bad\xff\"}\n")
	if err := os.WriteFile(filepath.Join(dir, "corrupt.jsonl"), header, 0600); err != nil {
		t.Fatal(err)
	}
	if got := listSessions(dir); len(got) != 0 {
		t.Fatalf("listed a session with a corrupted header: %#v", got)
	}
}

func TestSnapshotOrdersNonUTF8NamesLikeLossyRustPaths(t *testing.T) {
	dir := t.TempDir()
	names := []string{"\x80.jsonl", "é.jsonl"}
	stamp := time.Unix(1700000000, 0)
	for _, name := range names {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	_, files, _ := snapshotSessionFiles(dir, nil)
	if len(files) != 2 || filepath.Base(files[0]) != names[1] || filepath.Base(files[1]) != names[0] {
		t.Fatalf("unexpected snapshot order: %q", files)
	}
}
