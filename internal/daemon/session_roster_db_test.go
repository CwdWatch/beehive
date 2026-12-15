package daemon

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/db"
)

func TestRosterImporterIsIdempotent(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data := `{"type":"session","version":3,"id":"saved","timestamp":"2026-01-01T00:00:00Z","cwd":"/work"}` + "\n" + `{"type":"session_info","id":"name","timestamp":"2026-01-01T00:00:01Z","name":"Example"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "saved.jsonl"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := d.ImportLegacy(context.Background(), home); err != nil {
			t.Fatal(err)
		}
	}
	rows := listSessions(home)
	if len(rows) != 1 || rows[0].Name == nil || *rows[0].Name != "Example" {
		t.Fatalf("rows = %#v", rows)
	}
	var n int
	if err := d.QueryRow(`SELECT count(*) FROM session_info_stats`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("stats rows = %d, %v", n, err)
	}
}

func TestRosterReadsTranscriptDatabase(t *testing.T) {
	home := t.TempDir()
	store, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := store.Create(ctx, "root", `{"type":"session","version":3,"id":"root","timestamp":"2026-01-01T00:00:00Z","cwd":"/work"}`); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(ctx, "root", `{"type":"session_info","id":"name","timestamp":"2026-01-01T00:00:01Z","name":"Example"}`, `{"type":"message","id":"msg","parentId":"name","timestamp":"2026-01-01T00:00:02Z","message":{"role":"user","timestamp":1,"content":"hello"}}`); err != nil {
		t.Fatal(err)
	}
	if err := store.Create(ctx, "child", `{"type":"session","version":3,"id":"child","timestamp":"2026-01-01T00:00:00Z","cwd":"/work","parentSession":"root"}`); err != nil {
		t.Fatal(err)
	}
	rows := listSessions(home)
	if len(rows) != 1 || rows[0].ID != "root" || rows[0].Name == nil || *rows[0].Name != "Example" || rows[0].MessageCount != 1 {
		t.Fatalf("roster = %#v", rows)
	}
	if err := store.Append(ctx, "root", `{"type":"session_info","id":"updated","timestamp":"2026-01-01T00:00:03Z","name":"Updated"}`); err != nil {
		t.Fatal(err)
	}
	rows = listSessions(home)
	if len(rows) != 1 || rows[0].Name == nil || *rows[0].Name != "Updated" {
		t.Fatalf("updated roster = %#v", rows)
	}
	if err := store.Replace(ctx, "root", `{"type":"session","version":3,"id":"root","timestamp":"2026-01-01T00:00:00Z","cwd":"/work"}`, nil); err != nil {
		t.Fatal(err)
	}
	rows = listSessions(home)
	if len(rows) != 1 || rows[0].Name != nil || rows[0].MessageCount != 0 {
		t.Fatalf("replaced roster = %#v", rows)
	}
}

func TestRosterSkipsSessionsStoredInArtifactDirectories(t *testing.T) {
	home := t.TempDir()
	store, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, row := range []struct{ id, dir string }{
		{"saved", filepath.Join(home, "sessions")},
		{"leftover", filepath.Join(home, "session-artifacts", "saved", "sub-1")},
	} {
		if err := store.Create(ctx, row.id, `{"type":"session","version":3,"id":"`+row.id+`","timestamp":"2026-01-01T00:00:00Z","cwd":"/work"}`); err != nil {
			t.Fatal(err)
		}
		if err := store.RegisterSessionDir(ctx, row.id, row.dir); err != nil {
			t.Fatal(err)
		}
	}
	rows := listSessions(home)
	if len(rows) != 1 || rows[0].ID != "saved" {
		t.Fatalf("roster = %#v", rows)
	}
}

func TestCachedRosterInfoSkipsTheFoldState(t *testing.T) {
	home := t.TempDir()
	store, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := store.Create(ctx, "root", `{"type":"session","version":3,"id":"root","timestamp":"2026-01-01T00:00:00Z","cwd":"/work"}`); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(ctx, "root", `{"type":"message","id":"msg","timestamp":"2026-01-01T00:00:02Z","message":{"role":"user","timestamp":1,"content":"hello"}}`); err != nil {
		t.Fatal(err)
	}
	fresh, err := PrecomputeInfo(store, "root")
	if err != nil {
		t.Fatal(err)
	}
	// The fold state grows with every usage row; a cache hit must not decode it.
	if _, err := store.Database().Exec(`UPDATE session_info_stats SET info = 'not json'`); err != nil {
		t.Fatal(err)
	}
	cached, err := PrecomputeInfo(store, "root")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cached, fresh) {
		t.Fatalf("cached = %#v, fresh = %#v", cached, fresh)
	}
}

func TestRosterRefreshAfterTranscriptShortens(t *testing.T) {
	ctx := context.Background()
	store, err := core.TranscriptsForHome(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Create(ctx, "root", `{"type":"session","version":3,"id":"root","timestamp":"2026-01-01T00:00:00Z","cwd":"/work"}`); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(ctx, "root", `{"type":"session_info","id":"name","timestamp":"2026-01-01T00:00:01Z","name":"Original"}`, `{"type":"session_info","id":"later","timestamp":"2026-01-01T00:00:02Z","name":"Later"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := PrecomputeInfo(store, "root"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Database().Exec(`DELETE FROM session_entries WHERE session_id='root' AND seq=2`); err != nil {
		t.Fatal(err)
	}
	got, err := PrecomputeInfo(store, "root")
	if err != nil || got.Name == nil || *got.Name != "Original" {
		t.Fatalf("expected name from retained entry, got %#v, %v", got, err)
	}
	var seq int
	if err := store.Database().QueryRow(`SELECT through_seq FROM session_info_stats WHERE session_id='root'`).Scan(&seq); err != nil || seq != 1 {
		t.Fatalf("cache through %d, want 1: %v", seq, err)
	}
}

func TestRosterRefreshDoesNotBlockWriterOrRestoreReplacedEntries(t *testing.T) {
	store, err := core.TranscriptsForHome(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const header = `{"type":"session","version":3,"id":"root","timestamp":"2026-01-01T00:00:00Z","cwd":"/work"}`
	const original = `{"type":"session_info","id":"name","timestamp":"2026-01-01T00:00:01Z","name":"Before"}`
	const replacement = `{"type":"session_info","id":"name","timestamp":"2026-01-01T00:00:01Z","name":"After"}`
	if err := store.Replace(ctx, "root", header, []string{original}); err != nil {
		t.Fatal(err)
	}
	if _, err := PrecomputeInfo(store, "root"); err != nil {
		t.Fatal(err)
	}
	d := store.Database()
	tx, err := d.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var fold rosterFold
	if err := fold.read(ctx, tx, "root"); err != nil {
		t.Fatal(err)
	}
	// A replacement can have the very same header and last sequence number.
	if err := store.Replace(ctx, "root", header, []string{replacement}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := fold.save(ctx, d, "root"); err != nil {
		t.Fatal(err)
	}
	got, err := PrecomputeInfo(store, "root")
	if err != nil || got.Name == nil || *got.Name != "After" {
		t.Fatalf("stale metadata published: %#v, %v", got, err)
	}
}
