package daemon

import (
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
