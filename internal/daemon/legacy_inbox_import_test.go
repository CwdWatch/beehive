package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/db"
)

func TestImportLegacyInboxIdempotent(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "session-artifacts", "filename")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	logdir := filepath.Join(home, "sessions")
	if err := os.MkdirAll(logdir, 0700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(logdir, "filename.jsonl")
	transcript := `{"type":"session","version":3,"id":"actual-id","timestamp":"2026-01-01T00:00:00Z","cwd":"/"}` + "\n" + `{"type":"message","id":"row","timestamp":"2026-01-01T00:00:00Z","message":{"role":"toolResult"},"inputIds":["already-read"]}` + "\n"
	if err := os.WriteFile(log, []byte(transcript), 0600); err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(dir, core.InboxJournalFile)
	records := `{"kind":"message","id":"inbox-1","class":"agent-message","arrivedAtMs":1,"text":"read","meta":{"id":"already-read"}}` + "\n" + `{"kind":"message","id":"inbox-2","class":"agent-message","arrivedAtMs":2,"text":"keep","meta":{"id":"keep"}}` + "\n"
	if err := os.WriteFile(journal, []byte(records), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := importLegacyInboxes(context.Background(), home, d); err != nil {
		t.Fatal(err)
	}
	// A crash after mailbox commit but before moving the journal is safe to replay.
	if err := os.WriteFile(journal, []byte(records), 0600); err != nil {
		t.Fatal(err)
	}
	if err := importLegacyInboxes(context.Background(), home, d); err != nil {
		t.Fatal(err)
	}
	m, err := core.OpenMailboxDB(d, "actual-id")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	pending := m.Pending()
	if len(pending) != 1 || pending[0].ID != "keep" {
		t.Fatalf("pending: %+v", pending)
	}
	var saved mailboxInboxNotice
	if err := json.Unmarshal(pending[0].Message, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Notice.Text != "keep" || !saved.WithoutWake {
		t.Fatalf("notice: %+v", saved)
	}
	moved := filepath.Join(db.LegacyDir(home, "mailbox_legacy_inbox"), "session-artifacts", "filename", core.InboxJournalFile)
	if _, err := os.Stat(moved); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(journal); !os.IsNotExist(err) {
		t.Fatalf("journal remains: %v", err)
	}
}

func TestImportLegacyInboxHeaderless(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "session-artifacts", "session-id")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	logdir := filepath.Join(home, "sessions")
	if err := os.MkdirAll(logdir, 0700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(logdir, "session-id.jsonl")
	transcript := `{"type":"message","id":"row","timestamp":"2026-01-01T00:00:00Z","message":{"role":"toolResult"},"inputIds":["read"]}` + "\n"
	if err := os.WriteFile(log, []byte(transcript), 0600); err != nil {
		t.Fatal(err)
	}
	records := `{"kind":"message","id":"inbox-1","class":"agent-message","arrivedAtMs":1,"text":"read","meta":{"id":"read"}}` + "\n" + `{"kind":"message","id":"inbox-2","class":"agent-message","arrivedAtMs":2,"text":"keep","meta":{"id":"keep"}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, core.InboxJournalFile), []byte(records), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := importLegacyInboxes(context.Background(), home, d); err != nil {
		t.Fatal(err)
	}
	m, err := core.OpenMailboxDB(d, "session-id")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	pending := m.Pending()
	if len(pending) != 1 || pending[0].ID != "keep" {
		t.Fatalf("pending: %+v", pending)
	}
}
