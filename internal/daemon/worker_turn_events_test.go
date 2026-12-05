package daemon

import (
	"encoding/json"
	"testing"
	"time"
)

type turnEventHooks struct {
	SessionEngine
	progressClears  int
	turnCompletions int
}

func (e *turnEventHooks) ClearProgressNote() { e.progressClears++ }
func (e *turnEventHooks) OnTurnDone()        { e.turnCompletions++ }

func TestTurnEndHooksRunBeforeAbortGate(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.AbortRequested = true
	w.Core.SuppressAbortedRow = true
	engine := &turnEventHooks{}
	w.Engine = engine
	sink := newWorkerTurnEventSink(w, nil, LaneSteering)
	if sink.Emit(EngineEvent{Type: "agent_end", Payload: json.RawMessage(`{"messages":[]}`)}) {
		t.Fatal("aborted agent_end passed the gate")
	}
	if sink.Emit(EngineEvent{Type: "done", Payload: json.RawMessage(`{}`)}) {
		t.Fatal("aborted done passed the gate")
	}
	if engine.progressClears != 1 || engine.turnCompletions != 1 {
		t.Fatalf("pre-gate hooks = clears:%d done:%d", engine.progressClears, engine.turnCompletions)
	}
}

func TestProviderBlockRouteWithoutTargetEmitsStatus(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	events := w.Events.Subscribe()
	sink := newWorkerTurnEventSink(w, nil, LaneSteering)
	if !sink.Emit(EngineEvent{Type: "provider_block_route", Payload: json.RawMessage(`{"target":null,"diagnostic":"refusal"}`)}) {
		t.Fatal("provider block route was rejected")
	}
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for {
		select {
		case frame, ok := <-events:
			if !ok {
				t.Fatal("event stream closed before route status")
			}
			var envelope struct {
				Event struct {
					Message struct {
						CustomType string `json:"customType"`
						Details    struct {
							Severity      string `json:"severity"`
							TargetSession any    `json:"targetSession"`
						} `json:"details"`
					} `json:"message"`
				} `json:"event"`
			}
			if err := json.Unmarshal(frame.Payload, &envelope); err != nil {
				t.Fatalf("decode event payload: %v", err)
			}
			if envelope.Event.Message.CustomType != "provider-block-route-status" {
				continue
			}
			if envelope.Event.Message.Details.Severity != "error" || envelope.Event.Message.Details.TargetSession != nil {
				t.Fatalf("unexpected route status: %+v", envelope.Event.Message.Details)
			}
			settle := sink.Finish(nil)
			sink.CloseRunBoundary(settle, false)
			return
		case <-timer.C:
			t.Fatal("route status was not emitted")
		}
	}
}

func TestProjectedAbortGatingAndFrames(t *testing.T) {
	aborted := json.RawMessage(`{"role":"assistant","stopReason":"aborted"}`)
	if !isAbortedProjectedRow(engineEventProjection{Kind: "assistant_message", Message: aborted}) {
		t.Fatal("aborted assistant row not recognized")
	}
	if !isAbortSettleProjection(engineEventProjection{Kind: "tool_execution_end"}) {
		t.Fatal("tool settle must pass abort gate")
	}
	frames := eventFrames(engineEventProjection{Kind: "custom_message", Message: json.RawMessage(`{"role":"custom"}`)})
	if len(frames) != 2 {
		t.Fatalf("got %d frames", len(frames))
	}
	var first, second map[string]json.RawMessage
	_ = json.Unmarshal(frames[0], &first)
	_ = json.Unmarshal(frames[1], &second)
	if string(first["type"]) != `"message_start"` || string(second["type"]) != `"message_end"` {
		t.Fatalf("unexpected frames: %s %s", frames[0], frames[1])
	}
}

func TestCompactionLifecycleEventsPassAbortGate(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.AbortRequested, w.Core.TurnCancelled, w.Core.SuppressAbortedRow = true, true, true
	w.Core.Compacting = true
	sink := newWorkerTurnEventSink(w, nil, LaneSteering)
	defer sink.coalescer.Close()
	events := []EngineEvent{
		{Type: "compaction_start", Payload: mustJSON(CompactionStartEvent("manual", nil))},
		{Type: "custom_message", Payload: mustJSON(map[string]any{"message": map[string]any{"customType": "kernel"}})},
		{Type: "compaction_end", Payload: mustJSON(map[string]any{"type": "compaction_end", "reason": "manual"})},
	}
	for _, event := range events {
		if !sink.Emit(event) {
			t.Fatalf("compaction event %s did not pass abort gate", event.Type)
		}
	}
}

func TestCompactionStartAndEndEventsProduceFrames(t *testing.T) {
	for _, kind := range []string{"compaction_start", "compaction_end"} {
		frames := eventFrames(engineEventProjection{Kind: kind, Fields: map[string]json.RawMessage{"reason": json.RawMessage(`"manual"`)}})
		if len(frames) != 1 {
			t.Fatalf("%s produced %d frames", kind, len(frames))
		}
		var frame map[string]json.RawMessage
		if err := json.Unmarshal(frames[0], &frame); err != nil {
			t.Fatal(err)
		}
		if rawStringValue(frame["type"]) != kind || rawStringValue(frame["reason"]) != "manual" {
			t.Fatalf("unexpected %s frame: %s", kind, frames[0])
		}
	}
}

func TestWorkerTurnEventSinkFinishClosesOpenRun(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	events := w.Events.Subscribe()
	sink := newWorkerTurnEventSink(w, nil, LaneSteering)
	settle := sink.Finish(nil)
	if settle.Kind != TurnCompleted {
		t.Fatalf("settle = %#v", settle)
	}
	sink.CloseRunBoundary(settle, false)
	seen := map[string]bool{}
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for !seen["agent_end"] || !seen["turn_end"] {
		select {
		case frame, ok := <-events:
			if !ok {
				t.Fatal("event stream closed before boundary frames")
			}
			var envelope struct {
				Event struct {
					Type string `json:"type"`
				} `json:"event"`
			}
			if err := json.Unmarshal(frame.Payload, &envelope); err != nil {
				t.Fatalf("decode event payload: %v", err)
			}
			if envelope.Event.Type == "agent_end" || envelope.Event.Type == "turn_end" {
				seen[envelope.Event.Type] = true
			}
		case <-timer.C:
			t.Fatalf("missing boundary frames: %v", seen)
		}
	}
}

func TestWorkerTurnEventSinkAbortGateAndTurnSettle(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	events := w.Events.Subscribe()
	w.Core.AbortRequested, w.Core.TurnCancelled = true, true
	sink := newWorkerTurnEventSink(w, nil, LaneSteering)
	if sink.Emit(EngineEvent{Type: "assistant_message", Payload: json.RawMessage(`{"message":{"role":"assistant","stopReason":"end_turn"}}`)}) {
		t.Fatal("ordinary row passed abort gate")
	}
	if !sink.Emit(EngineEvent{Type: "agent_end", Payload: json.RawMessage(`{"messages":[{"role":"assistant","stopReason":"aborted"}],"aborted":true}`)}) {
		t.Fatal("aborted agent end did not pass")
	}
	settle := sink.Finish(nil)
	if settle.Kind != TurnAborted {
		t.Fatalf("settle = %#v", settle)
	}
	sink.CloseRunBoundary(settle, false)
	select {
	case frame := <-events:
		if len(frame.Payload) == 0 {
			t.Fatal("empty event payload")
		}
	default:
		t.Fatal("expected terminal session event")
	}
}
