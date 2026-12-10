package core

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

func TestLegacyUnreadRestoresPreviouslyDeliveredInboxAfterCompaction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mailbox")
	mailbox, err := openTestMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	input := Input{ID: "old-message", Kind: "inbox", Message: []byte(`{"text":"unread"}`)}
	if err := mailbox.Accept(&input); err != nil {
		t.Fatal(err)
	}
	if err := mailbox.Delivered(input.ID); err != nil {
		t.Fatal(err)
	}
	if err := mailbox.Compact(); err != nil {
		t.Fatal(err)
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	mailbox, err = openTestMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	if err := mailbox.RestoreLegacyUnread(input); err != nil {
		t.Fatal(err)
	}
	if !mailbox.Notified(input.ID) || len(mailbox.Pending()) != 1 {
		t.Fatalf("legacy unread message was not restored: %+v", mailbox.Pending())
	}
}

func TestMailboxNotifiedInboxRemainsUnreadAcrossCompaction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mailbox")
	mailbox, err := openTestMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	input := Input{ID: "message", Kind: "inbox", Message: []byte(`{"text":"unread"}`)}
	if err := mailbox.Accept(&input); err != nil {
		t.Fatal(err)
	}
	if err := mailbox.ConsumeMany([]string{input.ID}); err != nil {
		t.Fatal(err)
	}
	if err := mailbox.Compact(); err != nil {
		t.Fatal(err)
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	mailbox, err = openTestMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	if !mailbox.Notified(input.ID) || len(mailbox.Pending()) != 1 {
		t.Fatalf("lost notified unread inbox input: %+v", mailbox.Pending())
	}
	if err := mailbox.Delivered(input.ID); err != nil {
		t.Fatal(err)
	}
	if len(mailbox.Pending()) != 0 {
		t.Fatal("read inbox input is still pending")
	}
}

func TestMailboxLegacyImportMarkerSurvivesCompaction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mailbox")
	mailbox, err := openTestMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := mailbox.MarkLegacyImported("queue-snapshot"); err != nil {
		t.Fatal(err)
	}
	if err := mailbox.Compact(); err != nil {
		t.Fatal(err)
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	mailbox, err = openTestMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	if !mailbox.LegacyImported("queue-snapshot") {
		t.Fatal("compaction lost the import marker")
	}
}

func TestMailboxAcceptReplacingSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mailbox")
	mailbox, err := openTestMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	old := Input{ID: "old", Kind: "queue"}
	if err := mailbox.Accept(&old); err != nil {
		t.Fatal(err)
	}
	current := Input{ID: "new", Kind: "queue"}
	if err := mailbox.AcceptReplacing(&current, []string{old.ID}); err != nil {
		t.Fatal(err)
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	mailbox, err = openTestMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	if pending := mailbox.Pending(); !reflect.DeepEqual(pending, []Input{current}) || !mailbox.Withdrawn(old.ID) {
		t.Fatalf("reopened replacement: %+v", pending)
	}
}

func TestMailboxLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mailbox")
	m, err := openTestMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	a, b, c := Input{ID: "a", Kind: "prompt"}, Input{ID: "b", Kind: "steer"}, Input{ID: "c", Kind: "goal"}
	for _, x := range []*Input{&a, &b, &c} {
		if err := m.Accept(x); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Withdraw("b"); err != nil {
		t.Fatal(err)
	}
	if got, want := m.Pending(), []Input{a, c}; !reflect.DeepEqual(got, want) {
		t.Fatalf("pending: %#v", got)
	}
	if err := m.Recover(func(id string) bool { return id == "a" }); err != nil {
		t.Fatal(err)
	}
	if err := m.Delivered("a"); err != nil {
		t.Fatal(err)
	}
	if err := m.Compact(); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m, err = openTestMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if got, want := m.Pending(), []Input{c}; !reflect.DeepEqual(got, want) {
		t.Fatalf("reopened: %#v", got)
	}
}

func TestMailboxRetryAfterCompaction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mailbox")
	m, err := openTestMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	a := Input{ID: "a", Text: "original"}
	if err := m.Accept(&a); err != nil {
		t.Fatal(err)
	}
	if err := m.Delivered(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.Compact(); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m, err = openTestMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err := m.Accept(&a); err != nil {
		t.Fatal(err)
	}
	if got := m.Pending(); len(got) != 0 {
		t.Fatalf("redelivered: %#v", got)
	}
}

func openTestMailbox(path string) (*Mailbox, error) {
	d, err := db.OpenHome(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	return OpenMailboxDB(d, filepath.Base(path))
}
