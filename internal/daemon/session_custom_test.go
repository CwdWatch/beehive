package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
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

func TestSessionCustomEventsDoNotWaitForWorkerLock(t *testing.T) {
	for _, kind := range []string{"append", "refinement-row", "refinement-event"} {
		t.Run(kind, func(t *testing.T) {
			worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
			worker.Core.Store = NewSessionFile(t.TempDir(), nil, 0)
			worker.Core.Generation = "generation"
			setCreatedForTest(worker)
			origin := worker.refinementOrigin()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			loopCtx, stopLoop := context.WithCancel(context.Background())
			loop := newSessionLoop(loopCtx, worker.Core)
			worker.sessionMu.Lock()
			worker.sessionLoop, worker.sessionRefs = loop, 1
			worker.sessionMu.Unlock()
			defer func() { stopLoop(); <-loop.stopped }()
			events, _, unsubscribe := worker.Events.SubscribeFrom()
			defer unsubscribe()
			worker.Mu.Lock()
			locked := true
			defer func() {
				if locked {
					worker.Mu.Unlock()
				}
			}()
			done := make(chan struct{})
			go func() {
				row := map[string]any{"role": "custom", "customType": "note", "content": "notice", "display": true, "timestamp": 1}
				switch kind {
				case "append":
					worker.HandleAppendCustomMessage(map[string]any{"message": row})
				case "refinement-row":
					worker.emitRefinementRowForGeneration(origin, row)
				case "refinement-event":
					worker.emitRefinementEventForGeneration(origin, map[string]any{"type": "refine_complete"})
				}
				close(done)
			}()
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("custom event waited for worker lock")
			}
			select {
			case <-events:
			case <-ctx.Done():
				t.Fatal("custom event was not delivered")
			}
			worker.Mu.Unlock()
			locked = false
		})
	}
}

func TestSessionCustomEventsFollowParkedStream(t *testing.T) {
	for _, refine := range []bool{false, true} {
		name := "custom-message"
		if refine {
			name = "refinement-event"
		}
		t.Run(name, func(t *testing.T) {
			worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
			worker.Core.Store = NewSessionFile(t.TempDir(), nil, 0)
			worker.Core.Generation = "generation"
			setCreatedForTest(worker)
			events, _, unsubscribe := worker.Events.SubscribeFrom()
			defer unsubscribe()
			loop, release := worker.acquireSessionLoop()
			defer release()
			if err := loop.Do(context.Background(), func(session *SessionCore) error {
				worker.activeCoalescer = NewTurnStreamCoalescer(session.Generation)
				if !worker.activeCoalescer.ParkUpdate(AssistantSnapshot{Wire: json.RawMessage(`{"role":"assistant","content":[]}`)}, "text_delta", "prior") {
					return fmt.Errorf("stream update was not parked")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if refine {
				worker.emitRefinementEventForGeneration(worker.refinementOrigin(), map[string]any{"type": "refine_complete"})
			} else {
				response := worker.HandleAppendCustomMessage(map[string]any{"message": map[string]any{"customType": "note", "content": "later"}})
				if response["success"] != true {
					t.Fatalf("append: %+v", response)
				}
			}
			select {
			case frame := <-events:
				var body struct {
					Event struct {
						Type string `json:"type"`
					} `json:"event"`
				}
				if err := json.Unmarshal(frame.Payload, &body); err != nil {
					t.Fatal(err)
				}
				if body.Event.Type != "message_update" {
					t.Fatalf("first event = %s, want parked stream update", body.Event.Type)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("no event received")
			}
		})
	}
}

func TestRefinementOriginDoesNotWaitForWorkerLock(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	worker.Core.Store = NewSessionFile(t.TempDir(), nil, 0)
	worker.Core.Generation = "generation"
	setCreatedForTest(worker)
	want := &RefinementOrigin{SessionID: worker.Core.Store.SessionID(), Generation: "generation"}
	worker.Mu.Lock()
	locked := true
	defer func() {
		if locked {
			worker.Mu.Unlock()
		}
	}()
	result := make(chan *RefinementOrigin, 1)
	go func() { result <- worker.refinementOrigin() }()
	select {
	case got := <-result:
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("origin=%+v want=%+v", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("refinement origin waited for worker lock")
	}
	worker.Mu.Unlock()
	locked = false
}

func TestRestoreAdmissionsDoNotWaitForWorkerLock(t *testing.T) {
	for _, nextTurn := range []bool{false, true} {
		name := "actions"
		if nextTurn {
			name = "next-turn"
		}
		t.Run(name, func(t *testing.T) {
			worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
			setCreatedForTest(worker)
			mailbox, err := core.OpenMailbox(filepath.Join(t.TempDir(), "mailbox"))
			if err != nil {
				t.Fatal(err)
			}
			defer mailbox.Close()
			worker.mailbox = mailbox
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			loopCtx, stopLoop := context.WithCancel(context.Background())
			loop := newSessionLoop(loopCtx, worker.Core)
			worker.sessionMu.Lock()
			worker.sessionLoop, worker.sessionRefs = loop, 1
			worker.sessionMu.Unlock()
			defer func() { stopLoop(); <-loop.stopped }()
			worker.Mu.Lock()
			locked := true
			defer func() {
				if locked {
					worker.Mu.Unlock()
				}
			}()
			done := make(chan map[string]any, 1)
			go func() {
				if nextTurn {
					done <- worker.HandleRestoreNextTurn(map[string]any{"messages": []any{map[string]any{"customType": "note", "content": "parked"}}})
					return
				}
				done <- worker.HandleRestoreActions(map[string]any{"snapshot": map[string]any{"formatVersion": 1, "actions": []any{map[string]any{"id": "one", "source": "interactive", "delivery": "follow_up", "payload": map[string]any{"kind": "turn", "text": "action"}}}}})
			}()
			select {
			case response := <-done:
				if response["success"] != true {
					t.Fatalf("restore: %+v", response)
				}
			case <-ctx.Done():
				t.Fatal("restore waited for worker lock")
			}
			if len(mailbox.Pending()) != 1 {
				t.Fatalf("mailbox: %+v", mailbox.Pending())
			}
			worker.Mu.Unlock()
			locked = false
		})
	}
}

func TestParkedRowRecoveryRecognizesPersistedTranscript(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	store.Path = filepath.Join(t.TempDir(), "session.jsonl")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	mailbox, err := core.OpenMailbox(store.Path + ".mailbox")
	if err != nil {
		t.Fatal(err)
	}
	row := json.RawMessage(`{"role":"custom","customType":"note","content":"parked","display":true,"timestamp":1}`)
	input := core.Input{ID: "parked-id", Kind: "parked", Message: row}
	if err := mailbox.AcceptBatch([]*core.Input{&input}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PersistEntry("custom_message", map[string]json.RawMessage{"customType": json.RawMessage(`"note"`), "content": json.RawMessage(`"parked"`), "display": json.RawMessage(`true`), "inputId": json.RawMessage(`"parked-id"`)}, NowISO()); err != nil {
		t.Fatal(err)
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, _, _, err := openInputMailbox(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if rows := parkedRowsFromMailbox(reopened); len(rows) != 0 {
		t.Fatalf("persisted row recovered again: %+v", rows)
	}
}

func TestRestoredActionsSurviveMailboxReopen(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	store.Path = filepath.Join(t.TempDir(), "session.jsonl")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	setCreatedForTest(worker)
	mailbox, err := core.OpenMailbox(store.Path + ".mailbox")
	if err != nil {
		t.Fatal(err)
	}
	worker.mailbox = mailbox
	payload := map[string]any{"snapshot": map[string]any{"formatVersion": 1, "actions": []any{
		map[string]any{"id": "a1", "source": "interactive", "delivery": "next_turn_boundary", "payload": map[string]any{"kind": "turn", "text": "steer"}},
		map[string]any{"id": "a2", "source": "interactive", "delivery": "follow_up", "payload": map[string]any{"kind": "turn", "text": "follow"}},
	}}}
	if response := worker.HandleRestoreActions(payload); response["success"] != true {
		t.Fatalf("restore: %+v", response)
	}
	if len(mailbox.Pending()) != 2 {
		t.Fatalf("mailbox: %+v", mailbox.Pending())
	}
	if response := worker.HandleRestoreActions(payload); response["success"] != true {
		t.Fatalf("retry: %+v", response)
	}
	if len(mailbox.Pending()) != 2 || len(worker.Core.steeringItems()) != 1 || len(worker.Core.followUpItems()) != 1 {
		t.Fatal("restore retry duplicated actions")
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, steering, follow, err := openInputMailbox(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if len(steering) != 1 || steering[0].Message != "steer" || len(follow) != 1 || follow[0].Message != "follow" {
		t.Fatalf("recovered steering=%+v follow=%+v", steering, follow)
	}
}

func TestRestoreSessionActionsDispatchesToWorkerHandlers(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	setCreatedForTest(worker)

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
	setCreatedForTest(worker)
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
	store := NewSessionFile(t.TempDir(), nil, 0)
	store.Header.ID = "s1"
	store.publishStoreState()
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	worker.Core.Store = store
	worker.Core.Generation = "g1"
	setCreatedForTest(worker)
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
