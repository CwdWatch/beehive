package core

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLiveInboxDoesNotReadOrWriteLegacyJournal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, InboxJournalFile)
	source := []byte(`{"kind":"message","id":"inbox-1","class":"heartbeat","arrivedAtMs":1,"text":"legacy","meta":null}` + "\n")
	if err := os.WriteFile(path, source, 0600); err != nil {
		t.Fatal(err)
	}
	inbox := OpenSessionInbox(dir)
	if got := inbox.WaitingMessages(); len(got) != 0 {
		t.Fatalf("live inbox replayed legacy data: %+v", got)
	}
	inbox.Push(InboxNotice{Class: InboxClassHeartbeat, Text: "live"}, 2)
	inbox.Drain()
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(after, source) {
		t.Fatalf("live inbox modified legacy journal: %q", after)
	}
}
