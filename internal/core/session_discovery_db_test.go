package core

import (
	"context"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

func TestSessionDiscoveryUsesDatabase(t *testing.T) {
	home := t.TempDir()
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	store := OpenTranscripts(d)
	for _, h := range []struct{ id, line string }{
		{"old", `{"id":"old","cwd":"/work","timestamp":"2024-01-01T00:00:00Z"}`},
		{"new", `{"id":"new","cwd":"/work","timestamp":"2025-01-01T00:00:00Z"}`},
		{"child", `{"id":"child","cwd":"/work","parentSession":"old","timestamp":"2026-01-01T00:00:00Z"}`},
	} {
		if err := store.Create(context.Background(), h.id, h.line); err != nil {
			t.Fatal(err)
		}
	}
	dir := home
	got := FindMostRecentSessionForCWD(dir, "/work")
	if got == nil || *got != "new" {
		t.Fatalf("latest = %v", got)
	}
	resolved, err := ResolveSessionPath("old", "/work", dir)
	if err != nil || resolved.Path != "old" {
		t.Fatalf("resolve = %#v, %v", resolved, err)
	}
	if _, err := ResolveSessionPath("child", "/work", dir); err == nil {
		t.Fatal("child session listed as root")
	}
}
