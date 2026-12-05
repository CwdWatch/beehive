package daemon

import (
	"context"
	"encoding/json"
	"testing"
)

func TestBuildCustomMessageRowDefaultsAndReservedTypes(t *testing.T) {
	row, ok := buildCustomMessageRow(map[string]any{
		"customType": "note", "content": []any{"x"}, "details": nil,
	}, 123)
	if !ok {
		t.Fatal("valid custom message rejected")
	}
	if row["role"] != "custom" || row["display"] != true || row["timestamp"] != int64(123) {
		t.Fatalf("unexpected row defaults: %#v", row)
	}
	if _, exists := row["details"]; exists {
		t.Fatalf("null details should be omitted: %#v", row)
	}
	if _, ok := buildCustomMessageRow(map[string]any{"customType": "note", "content": 42}, 0); ok {
		t.Fatal("non-string/non-array content accepted")
	}
	if err := sessionCustomIntakeError(map[string]any{"customType": "inbox_notice"}); err == "" {
		t.Fatal("reserved inbox notice type accepted")
	}
}

func TestRestoreSessionActionsValidatesBeforeReturningQueueItems(t *testing.T) {
	snapshot := map[string]any{
		"formatVersion": float64(1),
		"actions": []any{map[string]any{
			"id": "a1", "source": "interactive", "delivery": "next_turn_boundary",
			"priority": "pinned", "queueKey": "heartbeat:one",
			"payload": map[string]any{
				"kind": "turn", "text": "hello", "preview": "heartbeat preview",
				"records":         []any{map[string]any{"ownerActionId": "a1"}},
				"executionPolicy": map[string]any{"nextTurnContextTiming": "preparation"},
				"images":          []any{map[string]any{"type": "image", "data": "x", "mimeType": "image/png"}},
			},
		}},
	}
	actions, err := restoreSessionActions(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if len(actions) != 1 {
		t.Fatalf("restored %d actions, want one", len(actions))
	}
	restored := actions[0]
	if restored.FollowUp || restored.Item.Priority != PriorityPinned || restored.Item.Message != "hello" || restored.Item.Policy != TurnDirect {
		t.Fatalf("wrong restored queue item: %#v", restored)
	}
	if restored.Item.Preview == nil || *restored.Item.Preview != "heartbeat preview" || restored.Item.QueueKey == nil || *restored.Item.QueueKey != "heartbeat:one" {
		t.Fatalf("preview or queue key was not restored: %#v", restored.Item)
	}
	if len(restored.Images) != 1 {
		t.Fatalf("restored %d images, want one", len(restored.Images))
	}
	fallback := restoredActionToQueueItem(
		map[string]any{"id": "a2", "source": "interactive", "priority": float64(7)},
		map[string]any{},
	)
	if fallback.Item.Priority != PriorityHuman {
		t.Fatalf("non-string priority should use source fallback, got %v", fallback.Item.Priority)
	}

	bad := map[string]any{
		"formatVersion": float64(1),
		"actions": []any{map[string]any{
			"id": "a1", "queueKey": inboxArrivalQueueKey,
			"payload": map[string]any{},
		}},
	}
	if actions, err := restoreSessionActions(bad); err == nil || actions != nil {
		t.Fatalf("reserved queue key should reject entire restore: actions=%#v err=%v", actions, err)
	}
}

func TestRestoreSessionActionsDispatchesToWorkerHandlers(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	worker.Core.Created = true

	restoreNextTurn := worker.DispatchCommand(context.Background(), "restore_next_turn", json.RawMessage(`{"messages":[{"customType":"note","content":"queued"}]}`))
	if !restoreNextTurn.Success || len(worker.Core.PendingNextTurn) != 1 {
		t.Fatalf("restore next turn: response=%+v pending=%+v", restoreNextTurn, worker.Core.PendingNextTurn)
	}

	restoreActions := worker.DispatchCommand(context.Background(), "restore_actions", json.RawMessage(`{"snapshot":{"formatVersion":1,"actions":[]}}`))
	data, ok := restoreActions.Data.(map[string]any)
	if !restoreActions.Success || !ok || data["restored"] != 0 {
		t.Fatalf("restore actions: %+v", restoreActions)
	}
}

func TestAppendCustomMessageDispatchPersistsAndBroadcasts(t *testing.T) {
	store := &SessionFile{byID: map[string]int{}}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	worker.Core.Created = true
	worker.Core.Store = store
	frames := worker.Events.Subscribe()
	response := worker.DispatchCommand(context.Background(), "append_custom_message", json.RawMessage(`{"message":{"customType":"note","content":"hello"}}`))
	if !response.Success || len(store.Entries) != 1 || store.Entries[0].Type != "custom_message" {
		t.Fatalf("append custom message: response=%+v entries=%+v", response, store.Entries)
	}
	for _, want := range []string{"message_start", "message_end"} {
		frame := <-frames
		var event struct {
			Event struct {
				Type string `json:"type"`
			} `json:"event"`
		}
		if frame.OutboundType != "session_event" || json.Unmarshal(frame.Payload, &event) != nil || event.Event.Type != want {
			t.Fatalf("event for %s: %+v", want, frame)
		}
	}
}

func TestRefinementCompletionIsGenerationScoped(t *testing.T) {
	store := &SessionFile{Header: SessionHeader{ID: "s1"}, byID: map[string]int{}}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	worker.Core.Store = store
	worker.Core.Generation = "g1"
	origin := worker.refinementOrigin()
	if origin == nil || *origin != (RefinementOrigin{SessionID: "s1", Generation: "g1"}) {
		t.Fatalf("refinement origin = %#v", origin)
	}
	frames := worker.Events.Subscribe()
	row := map[string]any{"customType": "refinement_result", "content": "accepted", "display": true}
	worker.emitRefinementRowForGeneration(origin, row)
	if len(store.Entries) != 1 || store.Entries[0].Type != "custom_message" {
		t.Fatalf("current-generation row was not persisted: %+v", store.Entries)
	}
	for _, want := range []string{"message_start", "message_end"} {
		frame := <-frames
		var event struct {
			Event struct {
				Type string `json:"type"`
			} `json:"event"`
		}
		if json.Unmarshal(frame.Payload, &event) != nil || event.Event.Type != want {
			t.Fatalf("event for %s: %+v", want, frame)
		}
	}
	worker.emitRefinementEventForGeneration(origin, map[string]any{"type": "refine_complete"})
	frame := <-frames
	var completion struct {
		Event struct {
			Type string `json:"type"`
		} `json:"event"`
	}
	if json.Unmarshal(frame.Payload, &completion) != nil || completion.Event.Type != "refine_complete" {
		t.Fatalf("completion event = %+v", frame)
	}

	worker.Core.Generation = "g2"
	worker.emitRefinementRowForGeneration(origin, row)
	worker.emitRefinementEventForGeneration(origin, map[string]any{"type": "refine_complete"})
	if len(store.Entries) != 1 {
		t.Fatalf("stale-generation row was persisted: %+v", store.Entries)
	}
	select {
	case frame := <-frames:
		t.Fatalf("stale-generation event was emitted: %+v", frame)
	default:
	}
}
