package daemon

import (
	"context"

	"github.com/csmoke66/beehive/internal/core"
	"testing"
	"time"
)

func TestSnapshotRejectsNegativeZeroOffset(t *testing.T) {
	dir := t.TempDir()
	store, err := core.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Create(context.Background(), "old", `{"type":"session","id":"old"}`); err != nil {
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
	if err := store.Create(context.Background(), "new", `{"type":"session","id":"new"}`); err != nil {
		t.Fatal(err)
	}
	cursor := "snapshot:" + id + ":-0"
	_, got, offset := snapshotSessionFiles(dir, &cursor)
	if len(got) != 2 || offset != 0 {
		t.Fatalf("invalid offset must restart discovery: files=%v offset=%d", got, offset)
	}
}
