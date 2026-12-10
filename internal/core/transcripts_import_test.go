package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

func TestTranscriptImportIdempotent(t *testing.T) {
	home := t.TempDir()
	for _, path := range []string{"sessions/a.jsonl", "session-artifacts/x/b.jsonl"} {
		full := filepath.Join(home, path)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		id := SessionIDFromRef(path)
		data := `{"type":"session","version":3,"id":"` + id + `","timestamp":"2020","cwd":"/"}` + "\n" + `{"type":"message","id":"one","timestamp":"2021"}` + "\n"
		if err := os.WriteFile(full, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	artifact := filepath.Join(home, "session-artifacts", "x", "inbox.jsonl")
	if err := os.WriteFile(artifact, []byte(`{"type":"message"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := importTranscripts(context.Background(), home, d); err != nil {
			t.Fatal(err)
		}
	}
	var sessions, entries int
	if err := d.QueryRow(`SELECT count(*) FROM sessions`).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT count(*) FROM session_entries`).Scan(&entries); err != nil {
		t.Fatal(err)
	}
	var summaries int
	if err := d.QueryRow(`SELECT count(*) FROM session_window_stats`).Scan(&summaries); err != nil {
		t.Fatal(err)
	}
	if sessions != 2 || entries != 2 || summaries != 2 {
		t.Fatalf("sessions=%d entries=%d summaries=%d", sessions, entries, summaries)
	}
	if _, err := os.Stat(artifact); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(db.LegacyDir(home, "sessions"), "sessions/a.jsonl")); err != nil {
		t.Fatal(err)
	}
}

func TestSessionManagerDatabaseRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	m := Persisted(home, filepath.Join(home, "sessions"))
	id := m.SessionID()
	if _, err := m.AppendSessionInfo("first"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AppendSessionState("active"); err != nil {
		t.Fatal(err)
	}
	reopened := OpenSession(home, filepath.Join(home, "sessions"), id)
	if reopened.SessionID() != id || len(reopened.GetEntries()) != len(m.GetEntries()) {
		t.Fatalf("round trip: id %q entries %d, want %q %d", reopened.SessionID(), len(reopened.GetEntries()), id, len(m.GetEntries()))
	}
	if _, err := os.Stat(filepath.Join(home, "sessions", id+".jsonl")); !os.IsNotExist(err) {
		t.Fatalf("unexpected transcript file: %v", err)
	}
}

func TestTranscriptImportRealCopy(t *testing.T) {
	home := os.Getenv("BEEHIVE_TRANSCRIPT_IMPORT_COPY")
	if home == "" {
		t.Skip("real copy not requested")
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := importTranscripts(context.Background(), home, d); err != nil {
		t.Fatal(err)
	}
	var sessions, entries int
	if err := d.QueryRow(`SELECT count(*) FROM sessions`).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT count(*) FROM session_entries`).Scan(&entries); err != nil {
		t.Fatal(err)
	}
	t.Logf("imported %d sessions, %d entries", sessions, entries)
}
