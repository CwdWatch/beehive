package daemon

import (
	"encoding/json"
	"testing"
)

func TestQueuePriorityPreservesEqualFIFOAndExistingOrder(t *testing.T) {
	queue := []QueuedItem{{Message: "a", Priority: PriorityPinned}, {Message: "b", Priority: PriorityBackground}, {Message: "c", Priority: PriorityBackground}}
	queue = EnqueuePriority(queue, QueuedItem{Message: "d", Priority: PriorityHuman})
	got := []string{queue[0].Message, queue[1].Message, queue[2].Message, queue[3].Message}
	want := []string{"a", "d", "b", "c"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}
func TestRestoredTurnPolicyUsesPreparationOnlyForDirect(t *testing.T) {
	var payload json.RawMessage = []byte(`{"executionPolicy":{"nextTurnContextTiming":"preparation"}}`)
	if restoredTurnPolicy(payload) != TurnDirect {
		t.Fatal("expected direct policy")
	}
	if restoredTurnPolicy([]byte(`{}`)) != TurnQueued {
		t.Fatal("expected queued default")
	}
}
