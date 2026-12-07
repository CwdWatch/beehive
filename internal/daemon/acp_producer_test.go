package daemon

import "testing"

func TestAcpProducerBuffersUntilSessionResponse(t *testing.T) {
	sink := make(AcpFrameSink, 2)
	p := NewAcpUpdateProducer("s", sink)
	if !p.Publish(map[string]any{"type": "text"}, 1, BeehiveEvent, nil) {
		t.Fatal("publish")
	}
	if len(sink) != 0 {
		t.Fatal("sent before admission")
	}
	p.CommitSessionNewResponse()
	frame := <-sink
	params := frame["params"].(map[string]any)
	update := params["update"].(map[string]any)
	meta := update["_meta"].(map[string]any)[BeehiveMetaNamespace].(map[string]any)
	if meta["eventSequence"] != uint64(1) && meta["eventSequence"] != float64(1) {
		t.Fatalf("%v", meta)
	}
}
func TestAcpProducerDoesNotChangeCallerMetadata(t *testing.T) {
	sink := make(AcpFrameSink, 1)
	p := NewAcpUpdateProducer("s", sink)
	payload := map[string]any{"existing": "kept", "outcome": "caller"}
	meta := map[string]any{BeehiveMetaNamespace: payload}
	update := map[string]any{"_meta": meta}
	if !p.Publish(update, 1, BeehiveResponseBoundary, nil) {
		t.Fatal("publish rejected")
	}
	if len(payload) != 2 || payload["existing"] != "kept" || payload["outcome"] != "caller" {
		t.Fatalf("publish changed caller metadata: %v", payload)
	}
	p.CommitSessionNewResponse()
	got := (<-sink)["params"].(map[string]any)["update"].(map[string]any)["_meta"].(map[string]any)[BeehiveMetaNamespace].(map[string]any)
	if _, ok := got["outcome"]; ok {
		t.Fatalf("boundary retained caller outcome: %v", got)
	}
}

func TestAcpProducerRejectsUpdateWhenSinkIsClosed(t *testing.T) {
	sink := make(AcpFrameSink, 1)
	p := NewAcpUpdateProducer("s", sink)
	p.CommitSessionNewResponse()
	close(sink)
	if p.Publish(map[string]any{"sessionUpdate": "agent_message_chunk"}, 1, BeehiveResponseBoundary, nil) {
		t.Fatal("published boundary to closed sink")
	}
}

func TestAcpProducerCloseFencesUpdates(t *testing.T) {
	p := NewAcpUpdateProducer("s", make(AcpFrameSink, 1))
	p.Close()
	if p.Publish(map[string]any{}, 0, BeehiveEvent, nil) {
		t.Fatal("closed producer accepted update")
	}
}

func TestAcpProducerOrdersAndCorrelatesEvents(t *testing.T) {
	sink := make(AcpFrameSink, 3)
	p := NewAcpUpdateProducer("s", sink)
	original := map[string]any{"existing": "kept"}
	update := map[string]any{"type": "text", "_meta": map[string]any{BeehiveMetaNamespace: original}}
	turn := p.BeginPrompt()
	if turn != 1 || p.ActivePromptTurn() != turn {
		t.Fatalf("prompt turn = %d, active = %d", turn, p.ActivePromptTurn())
	}
	if !p.Publish(update, turn, BeehiveEvent, nil) || !p.Publish(map[string]any{"type": "done"}, turn, BeehiveResponseBoundary, nil) {
		t.Fatal("publish rejected")
	}
	p.FinishPrompt(turn)
	if p.ActivePromptTurn() != 0 {
		t.Fatal("prompt turn remained active")
	}
	// The producer must detach nested caller-owned metadata before enqueueing.
	original["existing"] = "mutated"
	p.CommitSessionNewResponse()
	for sequence, wantPhase := range []BeehiveEventPhase{BeehiveEvent, BeehiveResponseBoundary} {
		frame := <-sink
		params := frame["params"].(map[string]any)
		gotUpdate := params["update"].(map[string]any)
		meta := gotUpdate["_meta"].(map[string]any)[BeehiveMetaNamespace].(map[string]any)
		if meta["eventSequence"] != uint64(sequence+1) && meta["eventSequence"] != float64(sequence+1) {
			t.Fatalf("sequence %d: %v", sequence+1, meta)
		}
		if meta["promptTurnId"] != uint64(turn) && meta["promptTurnId"] != float64(turn) {
			t.Fatalf("turn: %v", meta)
		}
		if meta["phase"] != string(wantPhase) {
			t.Fatalf("phase: got %v, want %v", meta["phase"], wantPhase)
		}
		if sequence == 0 && meta["existing"] != "kept" {
			t.Fatalf("existing metadata not preserved: %v", meta)
		}
	}
}
