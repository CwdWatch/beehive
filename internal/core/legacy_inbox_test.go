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

func TestReadLegacyInboxAppliesReadsAndWithdrawalsWithoutWriting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, InboxJournalFile)
	source := []byte(`{"kind":"message","id":"inbox-1","class":"agent-message","arrivedAtMs":1,"text":"read","meta":null}
{"kind":"message","id":"inbox-2","class":"heartbeat","arrivedAtMs":2,"text":"keep","meta":{"nested":{"n":123}}}
{"kind":"message","id":"inbox-3","class":"bash-done","arrivedAtMs":3,"text":"withdraw","meta":null}
{"kind":"read","ids":["inbox-1"]}
{"kind":"withdrawn","id":"inbox-3"}
`)
	if err := os.WriteFile(path, source, 0600); err != nil {
		t.Fatal(err)
	}
	messages, err := ReadLegacySessionInbox(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 || messages[0].ID != "inbox-2" || messages[0].Text != "keep" {
		t.Fatalf("legacy messages: %+v", messages)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(source, after) {
		t.Fatal("legacy import modified journal")
	}
	if err := os.WriteFile(path, append(source, []byte("bad-record\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadLegacySessionInbox(dir); err == nil {
		t.Fatal("corrupt legacy journal was ignored")
	}
}
