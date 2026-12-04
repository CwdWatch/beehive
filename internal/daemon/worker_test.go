package daemon

import (
	"context"
	"encoding/json"
	"testing"
)

func TestWorkerQueueProvenance(t *testing.T) {
	item := QueuedItem{Policy: TurnInjected, CustomMessage: json.RawMessage(`{"customType":"goal_context"}`)}
	if !isGoalContextItem(item) || !isInjectedPromptItem(item) {
		t.Fatal("goal context should be an injected prompt")
	}
	item.CustomMessage = json.RawMessage(`{"customType":"inbox_notice"}`)
	if !isInboxNoticeItem(item) || isInjectedPromptItem(item) {
		t.Fatal("inbox notice must keep its own provenance")
	}
	item.CustomMessage = json.RawMessage(`{"customType":"rlm_child_failure"}`)
	if isInjectedPromptItem(item) {
		t.Fatal("child status must keep its own provenance")
	}
}

func TestWorkerStateFacade(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	if w.Snapshot().ActiveSessionID != "active" {
		t.Fatal("worker did not initialize session state")
	}
	item := QueuedItem{Message: "hello"}
	if err := w.Enqueue(LaneSteering, item); err != nil {
		t.Fatal(err)
	}
	snapshot := w.Snapshot()
	if len(snapshot.Steering) != 1 || snapshot.Steering[0].Message != "hello" {
		t.Fatalf("unexpected snapshot: %#v", snapshot.Steering)
	}
	snapshot.Steering[0].Message = "changed"
	if w.Snapshot().Steering[0].Message != "hello" {
		t.Fatal("snapshot shares the live queue backing array")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := w.WaitIdle(ctx); err == nil {
		t.Fatal("non-idle worker unexpectedly passed wait")
	}
	if err := w.SetCompacting(true); err != nil {
		t.Fatal(err)
	}
	if err := w.SetCompacting(false); err != nil {
		t.Fatal(err)
	}
}
