package core

import (
	"context"
	"testing"
)

func TestHistorySnapshotReadsTranscriptDatabase(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	store, err := TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := store.Create(ctx, "history", `{"type":"session","version":3,"id":"history","timestamp":"2026-01-01T00:00:00Z","cwd":"/work"}`); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(ctx, "history", `{"type":"message","id":"one","timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","content":"hello"}}`); err != nil {
		t.Fatal(err)
	}
	manager := &SessionManager{sessionID: "history", window: &WindowedSessionStore{transcripts: store, path: "history"}}
	entries, err := manager.HistorySnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[1].ID != "one" {
		t.Fatalf("history = %#v", entries)
	}
}
