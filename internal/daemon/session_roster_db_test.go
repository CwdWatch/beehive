package daemon

import (
	"context"
	"os"
	"path/filepath"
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
