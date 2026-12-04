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

func TestGatherDeliveryBatchRespectsClassAndCustomBoundary(t *testing.T) {
	core := NewSessionCore("s")
	core.Steering = []QueuedItem{{Message: "a", Priority: PriorityHuman, Policy: TurnQueued}, {Message: "b", Priority: PriorityHuman, Policy: TurnQueued}, {Message: "custom", Priority: PriorityHuman, Policy: TurnQueued, CustomMessage: []byte(`{"role":"custom","customType":"x"}`)}, {Message: "d", Priority: PriorityHuman, Policy: TurnQueued}}
	batch := gatherDeliveryBatch(core, LaneSteering)
	if len(batch) != 2 || batch[0].Message != "a" || batch[1].Message != "b" {
		t.Fatalf("unexpected batch: %#v", batch)
	}
	next := gatherDeliveryBatch(core, LaneSteering)
	if len(next) != 1 || next[0].Message != "custom" {
		t.Fatalf("custom item should be solo: %#v", next)
	}
}

func TestQueuePriorityWireUsesSnakeCaseAndUnknownBackground(t *testing.T) {
	var priority QueuePriority
	if err := json.Unmarshal([]byte(`"future"`), &priority); err != nil || priority != PriorityBackground {
		t.Fatalf("unknown priority %v %v", priority, err)
	}
	encoded, err := json.Marshal(PriorityPinned)
	if err != nil || string(encoded) != `"pinned"` {
		t.Fatalf("encoded %s %v", encoded, err)
	}
}
