package web

import (
	"context"
	"encoding/json"
	"testing"
)

func TestFlowEventSerdeShapes(t *testing.T) {
	for _, tc := range []struct {
		event FlowEvent
		want  string
	}{{FlowEvent{Type: "progress", Message: ""}, `{"type":"progress","message":""}`}, {FlowEvent{Type: "authUrl", URL: "https://example", Instructions: nil}, `{"type":"authUrl","url":"https://example","instructions":null}`}, {FlowEvent{Type: "prompt", Prompt: "Code", Masked: false, AllowEmpty: true}, `{"type":"prompt","prompt":"Code","masked":false,"allowEmpty":true}`}, {FlowEvent{Type: "done", Outcome: &FlowOutcome{Kind: "cancelled"}}, `{"type":"done","outcome":{"kind":"cancelled"}}`}} {
		got, err := json.Marshal(tc.event)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tc.want {
			t.Errorf("got %s want %s", got, tc.want)
		}
	}
}
func TestFlowPollAndCancellationState(t *testing.T) {
	flow := NewFlowShared()
	flow.Progress("ready")
	events, next := flow.Poll(context.Background(), 0)
	if next != 1 || len(events) != 1 || events[0].Message != "ready" {
		t.Fatalf("events=%+v next=%d", events, next)
	}
	flow.push(FlowEvent{Type: "done", Outcome: &FlowOutcome{Kind: "cancelled"}})
	if !flow.IsDone() {
		t.Fatal("done flow not marked complete")
	}
	flow.Cancel()
	if !flow.Cancelled() {
		t.Fatal("cancel signal not observed")
	}
}
