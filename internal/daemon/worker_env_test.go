package daemon

import (
	"encoding/json"
	"testing"
)

func TestKillCloseReasonPayloadSemantics(t *testing.T) {
	cases := []struct {
		payload string
		reason  KillCloseReason
		wire    string
	}{{`{}`, KillReasonKilled, "killed"}, {`{"rlmCloseReason":"shutdown"}`, KillReasonShutdown, "shutdown"}, {`{"rlmCloseReason":"replaced"}`, KillReasonReplaced, "replaced"}, {`{"rlmCloseReason":"other"}`, KillReasonKilled, "killed"}}
	for _, test := range cases {
		got := KillCloseReasonFromPayload(json.RawMessage(test.payload))
		if got != test.reason || string(got.SessionClosedReason()) != test.wire || got.RecoveryOperation() != test.wire {
			t.Fatalf("%s => %v", test.payload, got)
		}
	}
}
