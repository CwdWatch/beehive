package core

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

// openWindow translates old fixture files to transcripts for window tests.
func openWindow(t *testing.T, path string) (*WindowedSessionStore, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	dir := t.TempDir()
	d, err := db.OpenHome(dir)
	if err != nil {
		return nil, err
	}
	store := OpenTranscripts(d)
	if err := store.Create(context.Background(), path, lines[0]); err != nil {
		return nil, err
	}
	if err := store.Append(context.Background(), path, lines[1:]...); err != nil {
		return nil, err
	}
	return OpenWindow(store, path)
}

func TestWindowTranscriptMissing(t *testing.T) {
	d, err := db.OpenHome(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	window, err := OpenWindow(OpenTranscripts(d), "missing")
	if err != nil || window != nil {
		t.Fatalf("missing window: %#v, %v", window, err)
	}
}

func TestWindowReadsTranscriptAndHydrates(t *testing.T) {
	d, err := db.OpenHome(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := OpenTranscripts(d)
	ctx := context.Background()
	header := `{"type":"session","id":"session-id","version":3,"cwd":"/tmp","timestamp":"2026-01-01T00:00:00Z"}`
	row := `{"type":"custom","id":"entry","parentId":null,"customType":"test","timestamp":"2026-01-01T00:00:00Z"}`
	if err := store.Create(ctx, "session-id", header); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(ctx, "session-id", row); err != nil {
		t.Fatal(err)
	}
	window, err := OpenWindow(store, "session-id")
	if err != nil || window == nil {
		t.Fatalf("open: %v", err)
	}
	if window.LeafID() != "entry" || len(window.Entries()) != 2 {
		t.Fatalf("unexpected window: %#v", window)
	}
	if err := window.EnsureFullHistory(); err != nil {
		t.Fatal(err)
	}
	if !window.FullHistory() || len(window.Entries()) != 2 {
		t.Fatalf("unexpected full history: %#v", window)
	}
}
