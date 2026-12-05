package daemon

import (
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestAgentInboxIdentityAndPushRetirement(t *testing.T) {
	first := core.OpenSessionInbox(t.TempDir())
	second := core.OpenSessionInbox(t.TempDir())
	engine := &AgentSessionEngine{}
	engine.SetInbox(first)
	notice := core.InboxNotice{Class: core.InboxClassHeartbeat, Text: "ping"}
	if _, ok := engine.PushToLiveInbox(second, notice, 1); ok {
		t.Fatal("retired/unpublished inbox accepted push")
	}
	message, ok := engine.PushToLiveInbox(first, notice, 1)
	if !ok || message.Text != "ping" {
		t.Fatalf("live inbox push failed: %#v, %v", message, ok)
	}
	engine.ClearInbox()
	if engine.IsLiveInbox(first) {
		t.Fatal("cleared inbox remains live")
	}
	if _, ok := engine.PushToLiveInbox(first, notice, 2); ok {
		t.Fatal("cleared inbox accepted push")
	}
}

func TestSessionInboxDrainRunsHookAfterUnlock(t *testing.T) {
	inbox := core.NewMemorySessionInbox()
	called := false
	inbox.SetReadHook(func(got *core.SessionInbox) {
		called = true
		if count, _, _ := got.Count(); count != 0 {
			t.Error("hook observed drained messages")
		}
	})
	inbox.Push(core.InboxNotice{Class: core.InboxClassHeartbeat, Text: "ping"}, 1)
	var handlers core.HostRequestHandlers
	core.RegisterInboxHostHandlers(inbox, &handlers)
	read, ok := handlers.Get(core.InboxReadRequestType)
	if !ok {
		t.Fatal("inbox read handler not registered")
	}
	if _, err := read(core.HostRequestPayload{}); err != nil || !called {
		t.Fatalf("read err=%v hook-called=%v", err, called)
	}
}
