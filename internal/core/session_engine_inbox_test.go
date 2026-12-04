package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionInboxJournalUsesSerdeTaggedMessageShape(t *testing.T) {
	dir := t.TempDir()
	x := OpenSessionInbox(dir)
	sender := "peer"
	x.Push(InboxNotice{Class: InboxClassAgentMessage, Sender: &sender, Text: "hello", Meta: map[string]any{"priority": "high"}}, 42)
	b, e := os.ReadFile(filepath.Join(dir, InboxJournalFile))
	if e != nil {
		t.Fatal(e)
	}
	line := strings.Split(strings.TrimSpace(string(b)), "\n")[1]
	var row map[string]any
	if e = json.Unmarshal([]byte(line), &row); e != nil {
		t.Fatal(e)
	}
	if row["kind"] != "message" || row["id"] != "inbox-1" || row["message"] != nil {
		t.Fatalf("wire shape: %s", line)
	}
	reopened := OpenSessionInbox(dir)
	if got := reopened.WaitingMessages(); len(got) != 1 || got[0].Text != "hello" {
		t.Fatalf("replay: %#v", got)
	}
}
