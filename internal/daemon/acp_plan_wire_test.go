package daemon

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAttachedGoalAndToolStatusesFromWire(t *testing.T) {
	sink := make(AcpFrameSink, 4)
	producer := NewAcpUpdateProducer("saved", sink)
	producer.CommitSessionNewResponse()
	producer.BeginPrompt()
	state := NewAcpDaemonState(AcpDaemonBinding{})
	state.Session = &AcpHostedSession{DaemonActiveSessionID: "active", Producer: producer}
	loop := newAttachedAcpEventLoop(nil, state, nil)
	for _, raw := range []string{
		`{"type":"session_event","activeSessionId":"active","event":{"type":"goal_update","goal":{"status":"active","objective":"ship","tokenBudget":100,"tokensUsed":7}}}`,
		`{"type":"session_event","activeSessionId":"active","event":{"type":"bash_end","runId":"run","exitCode":0,"cancelled":false}}`,
	} {
		var frame map[string]any
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&frame); err != nil {
			t.Fatal(err)
		}
		if !loop.apply(frame) {
			t.Fatal("event not applied")
		}
	}
	goal := (<-sink)["params"].(map[string]any)["update"].(map[string]any)
	meta := goal["_meta"].(map[string]any)[BeehiveMetaNamespace].(map[string]any)
	g := meta["goal"].(map[string]any)
	if g["status"] != "active" || g["objective"] != "ship" || g["tokenBudget"] != json.Number("100") || g["tokensUsed"] != json.Number("7") {
		t.Fatalf("goal = %#v", g)
	}
	tool := (<-sink)["params"].(map[string]any)["update"].(map[string]any)
	if tool["status"] != "completed" {
		t.Fatalf("tool = %#v", tool)
	}
}
