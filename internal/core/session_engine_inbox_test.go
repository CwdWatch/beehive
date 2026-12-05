package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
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
	if got := reopened.WaitingMessages(); len(got) != 1 || got[0].ID != "inbox-1" || got[0].Text != "hello" {
		t.Fatalf("replay: %#v", got)
	}
}

func TestSessionInboxTargetedReadPersistsAndKeepsIDsMonotonic(t *testing.T) {
	dir := t.TempDir()
	inbox := OpenSessionInbox(dir)
	inbox.Push(InboxNotice{Class: InboxClassAgentMessage, Text: "take"}, 10)
	keep := inbox.Push(InboxNotice{Class: InboxClassHeartbeat, Text: "keep"}, 20)
	class := InboxClassAgentMessage
	if got := inbox.DrainMatching(InboxReadFilter{Class: &class}); len(got) != 1 || got[0].Text != "take" {
		t.Fatalf("targeted read: %#v", got)
	}
	reopened := OpenSessionInbox(dir)
	if got := reopened.WaitingMessages(); len(got) != 1 || got[0].ID != keep.ID {
		t.Fatalf("targeted replay: %#v", got)
	}
	if got := reopened.Push(InboxNotice{Class: InboxClassHeartbeat}, 30); got.ID != "inbox-3" {
		t.Fatalf("next id = %q, want inbox-3", got.ID)
	}
}

func TestInboxHostReadHandlerFiltersAndRunsHookOnlyAfterSuccess(t *testing.T) {
	inbox := NewMemorySessionInbox()
	inbox.Push(InboxNotice{Class: InboxClassAgentMessage, Text: "agent"}, 1)
	inbox.Push(InboxNotice{Class: InboxClassHeartbeat, Text: "heartbeat"}, 2)
	hookCalls := 0
	inbox.SetReadHook(func(*SessionInbox) { hookCalls++ })
	var handlers HostRequestHandlers
	RegisterInboxHostHandlers(inbox, &handlers)
	read, ok := handlers.Get(InboxReadRequestType)
	if !ok {
		t.Fatal("read handler not registered")
	}
	response, err := read(HostRequestPayload{Data: json.RawMessage(`{"type":"rlm.inbox.read","class":"agent-message"}`)})
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Messages     []InboxMessage `json:"messages"`
		DrainedCount int            `json:"drainedCount"`
	}
	if err := json.Unmarshal(response, &result); err != nil {
		t.Fatal(err)
	}
	if result.DrainedCount != 1 || len(result.Messages) != 1 || result.Messages[0].Text != "agent" || hookCalls != 1 {
		t.Fatalf("read result %#v, hook calls %d", result, hookCalls)
	}
	if _, err := read(HostRequestPayload{Data: json.RawMessage(`{"unknown":true}`)}); err == nil {
		t.Fatal("unknown read filter field was accepted")
	}
	if hookCalls != 1 {
		t.Fatalf("failed read ran hook %d times", hookCalls)
	}
}

func TestInboxNoticeConversions(t *testing.T) {
	row := CreateAsyncBashCompletionMessage(12, "make test", 0, 7)
	notice, ok := InboxNoticeFields(KernelNotice{Row: row})
	if !ok || notice.Class != InboxClassBashDone || notice.Sender == nil || *notice.Sender != "make test" || notice.Meta.(map[string]any)["exitClass"] != "success" {
		t.Fatalf("bash notice: %#v, %v", notice, ok)
	}
	child, ok := ChildStatusNoticeFields(map[string]any{
		"customType": RlmChildTerminalNoticeCustomType,
		"content":    "exited",
		"details":    map[string]any{"sessionName": "worker"},
	})
	if !ok || child.Class != InboxClassChildExited || child.Sender == nil || *child.Sender != "worker" || child.Text != "exited" {
		t.Fatalf("child notice: %#v, %v", child, ok)
	}
	heartbeat, ok := HeartbeatNoticeFields("job-1", CustomMessage{Content: types.UserContent{Text: "fire"}})
	if !ok || heartbeat.Class != InboxClassHeartbeat || heartbeat.Sender == nil || *heartbeat.Sender != "job-1" || heartbeat.Text != "fire" {
		t.Fatalf("heartbeat notice: %#v, %v", heartbeat, ok)
	}
}
