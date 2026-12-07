package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInboxJournalMessageSerializationOrder(t *testing.T) {
	dir := t.TempDir()
	inbox := OpenSessionInbox(dir)
	sender := "peer"
	inbox.Push(InboxNotice{Class: InboxClassAgentMessage, Sender: &sender, Text: "hello"}, 42)
	inbox.Push(InboxNotice{Class: InboxClassHeartbeat, Text: "tick"}, 43)
	want := "{\"kind\":\"counter\",\"nextId\":0}\n" +
		"{\"kind\":\"message\",\"id\":\"inbox-1\",\"class\":\"agent-message\",\"arrivedAtMs\":42,\"sender\":\"peer\",\"text\":\"hello\",\"meta\":null}\n" +
		"{\"kind\":\"message\",\"id\":\"inbox-2\",\"class\":\"heartbeat\",\"arrivedAtMs\":43,\"text\":\"tick\",\"meta\":null}\n"
	check := func() {
		t.Helper()
		got, err := os.ReadFile(filepath.Join(dir, InboxJournalFile))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Fatalf("journal:\n%s\nwant:\n%s", got, want)
		}
	}
	check()
	OpenSessionInbox(dir)
	want = strings.Replace(want, `"nextId":0`, `"nextId":2`, 1)
	check()
}
