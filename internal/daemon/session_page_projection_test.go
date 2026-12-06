package daemon

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSavedSessionPageExcludesDanglingLinksAndProjectsState(t *testing.T) {
	dir := t.TempDir()
	for i, name := range []string{"old", "new"} {
		path := filepath.Join(dir, name+".jsonl")
		header := `{"type":"session","id":"` + name + `","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/tmp"}` + "\n"
		if err := os.WriteFile(path, []byte(header), 0600); err != nil {
			t.Fatal(err)
		}
		stamp := time.Unix(int64(100+i), 0)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "missing"), filepath.Join(dir, "broken.jsonl")); err != nil {
		t.Fatal(err)
	}
	limit := 1
	first, err := ScanSavedSessions(dir, nil, &limit, nil, "id", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Sessions) != 1 || first.Sessions[0]["id"] != "new" || first.Remaining != 1 || first.NextCursor == nil {
		t.Fatalf("first page: %#v", first)
	}
	if state, ok := first.Sessions[0]["state"]; !ok || state != nil {
		t.Fatalf("state: %#v", first.Sessions[0])
	}
	second, err := ScanSavedSessions(dir, first.NextCursor, &limit, nil, "id", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Sessions) != 1 || second.Sessions[0]["id"] != "old" || second.Remaining != 0 || second.NextCursor != nil {
		t.Fatalf("second page: %#v", second)
	}
}

func TestSavedSessionPageOrdersPreEpochTimestampsAsEpoch(t *testing.T) {
	dir := t.TempDir()
	for _, fixture := range []struct {
		name    string
		seconds int64
	}{{"a", -2}, {"b", -1}, {"c", 0}, {"d", 1}} {
		path := filepath.Join(dir, fixture.name+".jsonl")
		header := `{"type":"session","id":"` + fixture.name + `","timestamp":"2026-01-01T00:00:00Z","cwd":"/tmp"}` + "\n"
		if err := os.WriteFile(path, []byte(header), 0600); err != nil {
			t.Fatal(err)
		}
		stamp := time.Unix(fixture.seconds, 0)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	limit := 2
	first, err := ScanSavedSessions(dir, nil, &limit, nil, "id", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Sessions) != 2 || first.Sessions[0]["id"] != "d" || first.Sessions[1]["id"] != "a" || first.Remaining != 2 || first.NextCursor == nil {
		t.Fatalf("first page: %#v", first)
	}
	second, err := ScanSavedSessions(dir, first.NextCursor, &limit, nil, "id", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Sessions) != 2 || second.Sessions[0]["id"] != "b" || second.Sessions[1]["id"] != "c" || second.Remaining != 0 || second.NextCursor != nil {
		t.Fatalf("second page: %#v", second)
	}
}
