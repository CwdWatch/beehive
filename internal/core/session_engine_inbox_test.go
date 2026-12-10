package core

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestInboxAcknowledgementJournalFieldOrder(t *testing.T) {
	dir := t.TempDir()
	inbox := OpenSessionInbox(dir)
	inbox.Push(InboxNotice{Class: InboxClassAgentMessage, Text: "read"}, 1)
	class := InboxClassAgentMessage
	inbox.DrainMatching(InboxReadFilter{Class: &class})
	inbox.Push(InboxNotice{Class: InboxClassHeartbeat, Text: "withdraw"}, 2)
	inbox.WithdrawClass(InboxClassHeartbeat)
	inbox.Drain()
	data, err := os.ReadFile(filepath.Join(dir, InboxJournalFile))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	var records []string
	for _, line := range lines {
		if strings.Contains(line, `"kind":"read"`) || strings.Contains(line, `"kind":"withdrawn"`) || strings.Contains(line, `"kind":"drained"`) {
			records = append(records, line)
		}
	}
	want := []string{`{"kind":"read","ids":["inbox-1"]}`, `{"kind":"withdrawn","id":"inbox-2"}`, `{"kind":"drained"}`}
	if !slices.Equal(records, want) {
		t.Fatalf("records = %q, want %q", records, want)
	}
}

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
	inbox.SetReadHook(func(*SessionInbox, string, []InboxMessage) { hookCalls++ })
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

func TestChildStatusNoticeFieldsUsesExactWireKeys(t *testing.T) {
	for _, key := range []string{"CustomType", "Content"} {
		row := map[string]any{"customType": RlmChildTerminalNoticeCustomType, "content": "done"}
		if key == "CustomType" {
			row[key] = row["customType"]
			delete(row, "customType")
		} else {
			row[key] = row["content"]
			delete(row, "content")
		}
		if notice, ok := ChildStatusNoticeFields(row); ok {
			t.Fatalf("accepted %s: %#v", key, notice)
		}
	}
	row := map[string]any{"customType": RlmChildFailureCustomType, "content": "failed", "Details": map[string]any{"sessionName": "worker"}}
	notice, ok := ChildStatusNoticeFields(row)
	if !ok || notice.Class != InboxClassChildFailed || notice.Sender != nil || notice.Meta != nil {
		t.Fatalf("case-variant details: %#v, %v", notice, ok)
	}
	large := json.RawMessage(`{"customType":"rlm_child_failure","content":"failed","details":{"value":9007199254740993}}`)
	notice, ok = ChildStatusNoticeFields(large)
	if !ok || notice.Meta.(map[string]any)["value"] != json.Number("9007199254740993") {
		t.Fatalf("large metadata number: %#v, %v", notice, ok)
	}
}

func TestInboxJournalRustBytesAndMalformedReplay(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, InboxJournalFile)
	inbox := OpenSessionInbox(dir)
	inbox.Push(InboxNotice{Class: "agent-message", Text: "<hello>", Meta: nil}, 42)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\"kind\":\"counter\",\"nextId\":0}\n{\"kind\":\"message\",\"id\":\"inbox-1\",\"class\":\"agent-message\",\"arrivedAtMs\":42,\"text\":\"<hello>\",\"meta\":null}\n"
	if string(b) != want {
		t.Fatalf("journal = %q, want %q", b, want)
	}
	corrupt := `{"kind":"message","id":"other-9","class":"heartbeat","arrivedAtMs":1,"text":"keep","extra":true}` + "\n" +
		`{"kind":"message","id":"inbox-100","class":null,"arrivedAtMs":1,"text":"bad"}` + "\n" +
		`{"kind":"read","ids":null}` + "\n" + `{"kind":"withdrawn","id":null}` + "\n" +
		`{"kind":"counter","nextId":null}` + "\n" +
		`{"Kind":"drained"}` + "\n"
	if err := os.WriteFile(path, []byte(corrupt), 0600); err != nil {
		t.Fatal(err)
	}
	reopened := OpenSessionInbox(dir)
	if reopened.PersistenceError() == nil {
		t.Fatal("corrupt journal must be reported")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != corrupt {
		t.Fatalf("corrupt journal was overwritten: %q, %v", got, err)
	}
	var handlers HostRequestHandlers
	RegisterInboxHostHandlers(reopened, &handlers)
	count, _ := handlers.Get(InboxCountRequestType)
	response, err := count(HostRequestPayload{})
	if err != nil || !bytes.Contains(response, []byte("persistenceError")) {
		t.Fatalf("inbox count hid journal corruption: %s, %v", response, err)
	}
	if got := reopened.WaitingMessages(); len(got) != 1 || got[0].Text != "keep" {
		t.Fatalf("replay = %#v", got)
	}
	if got := reopened.Push(InboxNotice{Class: "heartbeat"}, 2); got.ID != "inbox-10" {
		t.Fatalf("id = %q", got.ID)
	}
}

func TestInboxReadStrictFieldAndEmptyResponse(t *testing.T) {
	inbox := NewMemorySessionInbox()
	var handlers HostRequestHandlers
	RegisterInboxHostHandlers(inbox, &handlers)
	read, _ := handlers.Get(InboxReadRequestType)
	if _, err := read(HostRequestPayload{Data: json.RawMessage(`{"Class":"heartbeat"}`)}); err == nil {
		t.Fatal("case-variant field accepted")
	}
	response, err := read(HostRequestPayload{Data: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	if string(response) != `{"drainedCount":0,"messages":[]}` {
		t.Fatalf("response = %s", response)
	}
}

func TestUnreadableInboxReusesMemoryQueue(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, InboxJournalFile), []byte("{bad json}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	inbox := OpenSessionInbox(dir)
	inbox.Push(InboxNotice{Class: "agent-message", Text: "retain in memory"}, 1)
	if _, err := inbox.PushDurable(InboxNotice{Class: "agent-message", Text: "must reject"}, 2); err == nil {
		t.Fatal("durable push accepted an unreadable journal")
	}
	reused := OpenOrReuseSessionInbox(inbox, dir)
	if reused != inbox || len(reused.WaitingMessages()) != 1 || reused.WaitingMessages()[0].Text != "retain in memory" {
		t.Fatalf("unreadable inbox reopened and lost memory-only messages: %#v", reused.WaitingMessages())
	}
}
