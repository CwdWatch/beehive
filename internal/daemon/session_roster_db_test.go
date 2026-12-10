package daemon

import (
	"context"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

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
