package daemon

import (
	"encoding/json"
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

func TestRetiredInboxCannotWithdrawReplacementBashCompletion(t *testing.T) {
	engine := &AgentSessionEngine{}
	retired, replacement := core.NewMemorySessionInbox(), core.NewMemorySessionInbox()
	engine.SetInbox(retired)
	engine.SetInbox(replacement)
	worker := NewWorker(WorkerConfig{}, engine)
	row, err := json.Marshal(map[string]any{"customType": core.ASYNC_BASH_COMPLETION_CUSTOM_TYPE, "details": map[string]any{"pid": 42, "command": "fixture"}})
	if err != nil {
		t.Fatal(err)
	}
	worker.Core.Enqueue(LaneFollowUp, QueuedItem{CustomMessage: row})
	notice := core.BashConsumedNotice{PID: 42, Command: "fixture"}
	worker.WithdrawBashCompletion(retired, engine, notice)
	if len(worker.Core.FollowUp) != 1 {
		t.Fatal("retired inbox removed the replacement's completion")
	}
	worker.WithdrawBashCompletion(replacement, engine, notice)
	if len(worker.Core.FollowUp) != 0 {
		t.Fatal("live inbox did not remove its completion")
	}
}

func TestWorkerInboxReadReconcilesQueuedNotices(t *testing.T) {
	engine := &AgentSessionEngine{config: AgentEngineConfig{AgentDir: t.TempDir()}}
	inbox := core.NewMemorySessionInbox()
	engine.SetInbox(inbox)
	worker := NewWorker(WorkerConfig{}, engine)
	worker.Core.IgnoredBackgroundWakes = 3
	if err := worker.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(worker.Stop)
	inbox.SetReadHook(engine.InboxReadHook())
	inbox.Push(core.InboxNotice{Class: core.InboxClassHeartbeat, Text: "ping"}, 1)
	var handlers core.HostRequestHandlers
	core.RegisterInboxHostHandlers(inbox, &handlers)
	read, ok := handlers.Get(core.InboxReadRequestType)
	if !ok {
		t.Fatal("missing inbox read handler")
	}
	if _, err := read(core.HostRequestPayload{}); err != nil {
		t.Fatal(err)
	}
	worker.Mu.Lock()
	defer worker.Mu.Unlock()
	if !worker.Core.InboxReadSincePickup || worker.Core.IgnoredBackgroundWakes != 0 {
		t.Fatalf("inbox read not reconciled: read=%t, ignored wakes=%d", worker.Core.InboxReadSincePickup, worker.Core.IgnoredBackgroundWakes)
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
