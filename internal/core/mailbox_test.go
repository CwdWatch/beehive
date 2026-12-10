package core

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestMailboxBatchAdmissionIsAtomicAndIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mailbox")
	mailbox, err := OpenMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	items := []*Input{{ID: "one", Kind: "queue", Text: "one"}, {ID: "two", Kind: "queue", Text: "two"}}
	mailbox.write = func(file *os.File, data []byte) (int, error) {
		if bytes.Contains(data, []byte("two")) {
			return file.Write(data[:len(data)/2])
		}
		return file.Write(data)
	}
	if err := mailbox.AcceptBatch(items); err == nil {
		t.Fatal("partial batch append succeeded")
	}
	if len(mailbox.Pending()) != 0 {
		t.Fatal("partial batch became visible")
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	mailbox, err = OpenMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	if len(mailbox.Pending()) != 0 {
		t.Fatal("partial batch survived replay")
	}
	writes, syncs := 0, 0
	mailbox.write = func(file *os.File, data []byte) (int, error) { writes++; return file.Write(data) }
	mailbox.syncFile = func(file *os.File) error { syncs++; return file.Sync() }
	if err := mailbox.AcceptBatch(items); err != nil {
		t.Fatal(err)
	}
	if err := mailbox.AcceptBatch([]*Input{items[0], items[0], items[1]}); err != nil {
		t.Fatal(err)
	}
	if writes != 1 || syncs != 1 {
		t.Fatalf("writes=%d syncs=%d", writes, syncs)
	}
	if got := mailbox.Pending(); !reflect.DeepEqual(got, []Input{*items[0], *items[1]}) {
		t.Fatalf("pending = %+v", got)
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	mailbox, err = OpenMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	if got := mailbox.Pending(); !reflect.DeepEqual(got, []Input{*items[0], *items[1]}) {
		t.Fatalf("replayed = %+v", got)
	}
}

func TestLegacyUnreadRestoresPreviouslyDeliveredInboxAfterCompaction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mailbox")
	mailbox, err := OpenMailbox(path)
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
	mailbox, err = OpenMailbox(path)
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
	mailbox, err := OpenMailbox(path)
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
	mailbox, err = OpenMailbox(path)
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
	mailbox, err := OpenMailbox(path)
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
	mailbox, err = OpenMailbox(path)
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
	mailbox, err := OpenMailbox(path)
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
	mailbox, err = OpenMailbox(path)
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
	m, err := OpenMailbox(path)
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
	m, err = OpenMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if got, want := m.Pending(), []Input{c}; !reflect.DeepEqual(got, want) {
		t.Fatalf("reopened: %#v", got)
	}
}

func TestMailboxTornAndCorrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mailbox")
	m, err := OpenMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		x := Input{ID: id}
		if err := m.Accept(&x); err != nil {
			t.Fatal(err)
		}
	}
	m.Close()
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(original, []byte(`{"record":`)...), 0600); err != nil {
		t.Fatal(err)
	}
	m, err = OpenMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Pending()) != 2 {
		t.Fatal(m.Pending())
	}
	m.Close()
	original[10] ^= 1
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if m, err = OpenMailbox(path); err == nil {
		m.Close()
		t.Fatal("corruption accepted")
	}
}

func TestMailboxCrashPoints(t *testing.T) {
	for _, point := range []string{"accept-write", "accept-sync", "delivery-sync", "compact-write", "compact-sync", "compact-rename", "compact-dir"} {
		t.Run(point, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "mailbox")
			m, err := OpenMailbox(path)
			if err != nil {
				t.Fatal(err)
			}
			a := Input{ID: "a"}
			if err := m.Accept(&a); err != nil {
				t.Fatal(err)
			}
			fail := errors.New("crash")
			switch point {
			case "accept-write":
				m.write = func(f *os.File, b []byte) (int, error) { n, _ := f.Write(b[:len(b)/2]); return n, fail }
				b := Input{ID: "b"}
				if m.Accept(&b) == nil {
					t.Fatal("expected failure")
				}
				if m.Accept(&Input{ID: "c"}) == nil {
					t.Fatal("failed mailbox accepted another input")
				}
			case "compact-write":
				m.write = func(f *os.File, b []byte) (int, error) { n, _ := f.Write(b[:len(b)/2]); return n, fail }
				if m.Compact() == nil {
					t.Fatal("expected failure")
				}
			case "accept-sync":
				m.syncFile = func(*os.File) error { return fail }
				b := Input{ID: "b"}
				if m.Accept(&b) == nil {
					t.Fatal("expected failure")
				}
			case "delivery-sync":
				m.syncFile = func(*os.File) error { return fail }
				if m.Delivered("a") == nil {
					t.Fatal("expected failure")
				}
			case "compact-sync":
				m.syncFile = func(*os.File) error { return fail }
				if m.Compact() == nil {
					t.Fatal("expected failure")
				}
			case "compact-rename":
				m.rename = func(string, string) error { return fail }
				if m.Compact() == nil {
					t.Fatal("expected failure")
				}
			case "compact-dir":
				m.syncDir = func(string) error { return fail }
				if m.Compact() == nil {
					t.Fatal("expected failure")
				}
			}
			m.Close()
			m, err = OpenMailbox(path)
			if err != nil {
				t.Fatal(err)
			}
			defer m.Close()
			// A transcript row makes a delivery interrupted before its marker safe to replay.
			if point == "delivery-sync" {
				if err := m.Recover(func(id string) bool { return id == "a" }); err != nil {
					t.Fatal(err)
				}
				if len(m.Pending()) != 0 {
					t.Fatal(m.Pending())
				}
				return
			}
			found := 0
			for _, x := range m.Pending() {
				if x.ID == "a" {
					found++
				}
			}
			if found != 1 {
				t.Fatalf("acknowledged input count %d", found)
			}
		})
	}
}

func TestMailboxRetryAfterCompaction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mailbox")
	m, err := OpenMailbox(path)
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
	m, err = OpenMailbox(path)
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
