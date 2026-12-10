package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

func TestMailboxBatchRollback(t *testing.T) {
	d, err := db.OpenHome(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m, err := OpenMailboxDB(d, "session")
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.Exec(`CREATE TRIGGER fail_second BEFORE INSERT ON mailbox_ids WHEN NEW.input_id='two' BEGIN SELECT RAISE(ABORT, 'injected'); END`)
	if err != nil {
		t.Fatal(err)
	}
	items := []*Input{{ID: "one"}, {ID: "two"}}
	if err = m.AcceptBatch(items); err == nil {
		t.Fatal("batch succeeded")
	}
	m, err = OpenMailboxDB(d, "session")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Pending()) != 0 || m.Has("one") {
		t.Fatalf("partial batch persisted: %v", m.Pending())
	}
	if _, err = d.Exec(`DROP TRIGGER fail_second`); err != nil {
		t.Fatal(err)
	}
	if err = m.AcceptBatch(items); err != nil {
		t.Fatal(err)
	}
	if err = m.AcceptBatch(items); err != nil {
		t.Fatal(err)
	}
	m, err = OpenMailboxDB(d, "session")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := m.Pending(), []Input{*items[0], *items[1]}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestMailboxImporterIdempotent(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "different-name.jsonl")
	if err := os.WriteFile(path, []byte("{\"id\":\"session-id\"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	input := Input{ID: "input", Kind: "queue"}
	record, err := json.Marshal(mailboxRecord{Action: "accepted", Input: &input})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(record)
	line, err := json.Marshal(legacyMailboxLine{Record: record, Checksum: hex.EncodeToString(sum[:])})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".mailbox", append(line, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(home, "session-artifacts", "parent", "sub-child", "child.jsonl")
	if err := os.MkdirAll(filepath.Dir(nested), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nested, []byte("{\"id\":\"child-id\"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nested+".mailbox", append(line, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := importMailboxes(context.Background(), home, d); err != nil {
			t.Fatal(err)
		}
	}
	m, err := OpenMailboxDB(d, "session-id")
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Pending(); !reflect.DeepEqual(got, []Input{input}) {
		t.Fatalf("got %v", got)
	}
	child, err := OpenMailboxDB(d, "child-id")
	if err != nil {
		t.Fatal(err)
	}
	if got := child.Pending(); !reflect.DeepEqual(got, []Input{input}) {
		t.Fatalf("child got %v", got)
	}
	if _, err := os.Stat(filepath.Join(db.LegacyDir(home, "mailbox"), "session-artifacts", "parent", "sub-child", "child.jsonl.mailbox")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(db.LegacyDir(home, "mailbox"), "sessions", "different-name.jsonl.mailbox")); err != nil {
		t.Fatal(err)
	}
}

func TestMailboxRestoreLegacyUnreadManyAtomic(t *testing.T) {
	d, err := db.OpenHome(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m, err := OpenMailboxDB(d, "session")
	if err != nil {
		t.Fatal(err)
	}
	old := Input{ID: "old", Kind: "inbox"}
	if err := m.Accept(&old); err != nil {
		t.Fatal(err)
	}
	if err := m.Delivered(old.ID); err != nil {
		t.Fatal(err)
	}
	_, err = d.Exec(`CREATE TRIGGER fail_new BEFORE INSERT ON mailbox_ids WHEN NEW.input_id='new' BEGIN SELECT RAISE(ABORT, 'injected'); END`)
	if err != nil {
		t.Fatal(err)
	}
	items := []Input{old, {ID: "new", Kind: "inbox"}}
	if err = m.RestoreLegacyUnreadMany(items, "legacy"); err == nil {
		t.Fatal("batch succeeded")
	}
	m, err = OpenMailboxDB(d, "session")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Pending()) != 0 || m.LegacyImported("legacy") {
		t.Fatal("partial import persisted")
	}
	if _, err = d.Exec(`DROP TRIGGER fail_new`); err != nil {
		t.Fatal(err)
	}
	if err = m.RestoreLegacyUnreadMany(items, "legacy"); err != nil {
		t.Fatal(err)
	}
	if err = m.RestoreLegacyUnreadMany(items, "legacy"); err != nil {
		t.Fatal(err)
	}
	m, err = OpenMailboxDB(d, "session")
	if err != nil {
		t.Fatal(err)
	}
	if !m.LegacyImported("legacy") || !m.Notified("old") || !reflect.DeepEqual(m.Pending(), items) {
		t.Fatalf("bad restored state: %v", m.Pending())
	}
}
