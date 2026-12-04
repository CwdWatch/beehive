package daemon

import (
	"github.com/csmoke66/beehive/internal/core"
	"testing"
)

func TestAgentInboxSlotsIdentityAndPushRetirement(t *testing.T) {
	first := core.OpenSessionInbox(t.TempDir())
	second := core.OpenSessionInbox(t.TempDir())
	slots := &AgentInboxSlots{}
	slots.SetInbox(first)
	notice := core.InboxNotice{Class: core.InboxClassHeartbeat, Text: "ping"}
	if _, ok := slots.PushToLive(second, notice, 1); ok {
		t.Fatal("retired/unpublished inbox accepted push")
	}
	message, ok := slots.PushToLive(first, notice, 1)
	if !ok || message.Text != "ping" {
		t.Fatalf("live inbox push failed: %#v, %v", message, ok)
	}
	slots.ClearInbox()
	if slots.IsLive(first) {
		t.Fatal("cleared inbox remains live")
	}
	if _, ok := slots.PushToLive(first, notice, 2); ok {
		t.Fatal("cleared inbox accepted push")
	}
}
