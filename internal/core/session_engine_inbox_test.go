package core

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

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
