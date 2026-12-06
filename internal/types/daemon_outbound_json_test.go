package types

import (
	"encoding/json"
	"testing"
)

func TestDaemonSessionSnapshotUnknownFieldRoundTrip(t *testing.T) {
	var snapshot DaemonSessionSnapshot
	if err := json.Unmarshal([]byte(`{"activeSessionId":"a","summary":{},"state":{},"messages":[],"lastEventSequence":4,"future":true}`), &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Rest.Keys) != 1 || snapshot.Rest.Keys[0] != "future" {
		t.Fatalf("rest=%v", snapshot.Rest.Keys)
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["future"]) != "true" {
		t.Fatalf("future=%s", fields["future"])
	}
}

func TestDaemonOutboundOptionalNullFieldsOmitted(t *testing.T) {
	cases := []struct{ input, expected string }{
		{`{"type":"response","command":"x","success":true,"id":null,"data":null,"error":null,"errorInfo":null,"future":null}`, `{"type":"response","command":"x","success":true,"future":null}`},
		{`{"type":"roster_update","changed":[],"removed":null,"resync":null}`, `{"type":"roster_update","changed":[]}`},
		{`{"type":"session_event","activeSessionId":"s","event":{},"meta":null}`, `{"type":"session_event","activeSessionId":"s","event":{}}`},
		{`{"type":"session_binding","previousActiveSessionId":"a","activeSessionId":"b","sessionId":null,"sessionFile":"f"}`, `{"type":"session_binding","previousActiveSessionId":"a","activeSessionId":"b","sessionFile":"f"}`},
	}
	for _, tc := range cases {
		var outbound DaemonOutbound
		if err := json.Unmarshal([]byte(tc.input), &outbound); err != nil {
			t.Fatalf("decode %s: %v", tc.input, err)
		}
		got, err := json.Marshal(outbound)
		if err != nil || string(got) != tc.expected {
			t.Errorf("marshal %s: got %s, %v; want %s", tc.input, got, err, tc.expected)
		}
	}
}
