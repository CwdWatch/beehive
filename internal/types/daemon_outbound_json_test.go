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

func TestDaemonOutboundRequiredValueFieldsAllowNull(t *testing.T) {
	cases := []string{
		`{"type":"session_event","activeSessionId":"s","event":null}`,
		`{"type":"side_question_event","activeSessionId":"s","event":null}`,
		`{"type":"roster_update","changed":null}`,
		`{"type":"session_attached","activeSessionId":"s","state":null,"messages":[]}`,
		`{"type":"session_replaced","activeSessionId":"s","state":null,"messages":[]}`,
	}
	for _, input := range cases {
		var outbound DaemonOutbound
		if err := json.Unmarshal([]byte(input), &outbound); err != nil {
			t.Fatalf("decode %s: %v", input, err)
		}
		got, err := json.Marshal(outbound)
		if err != nil || string(got) != input {
			t.Errorf("round trip %s: got %s, %v", input, got, err)
		}
	}
	for _, input := range []string{
		`{"type":"session_event","activeSessionId":"s"}`,
		`{"type":"session_event","activeSessionId":null,"event":null}`,
	} {
		var outbound DaemonOutbound
		if err := json.Unmarshal([]byte(input), &outbound); err == nil {
			t.Errorf("accepted invalid outbound %s", input)
		}
	}
}

func TestDaemonOutboundOptionalNullFieldsOmitted(t *testing.T) {
	cases := []struct{ input, expected string }{
		{`{"type":"response","command":"x","success":true,"id":null,"data":null,"error":null,"errorInfo":null,"future":null}`, `{"type":"response","command":"x","success":true,"future":null}`},
		{`{"type":"roster_update","changed":[],"removed":null,"resync":null}`, `{"type":"roster_update","changed":[]}`},
		{`{"type":"session_list_item","command":"list","session":{"path":"p","id":"i","cwd":"c","created":"a","modified":"b","messageCount":0,"firstMessage":"","state":null,"usage":null,"model":null,"future":null}}`, `{"type":"session_list_item","command":"list","session":{"path":"p","id":"i","cwd":"c","created":"a","modified":"b","messageCount":0,"firstMessage":"","future":null}}`},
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

// Rust DaemonSessionSnapshot uses Value for summary/state and Option<Value> for
// the optional fields; serde accepts null values and omits null options.
func TestDaemonSessionSnapshotNullValues(t *testing.T) {
	input := `{"activeSessionId":"s","summary":null,"state":null,"messages":[],"sessionContext":null,"sessionTree":null,"lastEventSequence":0,"parent":null,"children":null}`
	want := `{"activeSessionId":"s","summary":null,"state":null,"messages":[],"lastEventSequence":0}`
	var snapshot DaemonSessionSnapshot
	if err := json.Unmarshal([]byte(input), &snapshot); err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(snapshot)
	if err != nil || string(got) != want {
		t.Fatalf("got %s, %v; want %s", got, err, want)
	}
}
