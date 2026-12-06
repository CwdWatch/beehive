package daemon

import (
	"encoding/json"
	"fmt"
	"testing"
)

// TestAcpInitializePreservesRequestID covers the full parse-to-response framing path.
func TestAcpInitializePreservesRequestID(t *testing.T) {
	incoming, parseError := ParseLine(`{"jsonrpc":"2.0","id":9007199254740993,"method":"initialize","params":{"protocolVersion":1}}`)
	if parseError != nil {
		t.Fatal(parseError)
	}
	sink := make(AcpFrameSink, 1)
	AcpHandleInitialize(incoming.ID, incoming.Params.(map[string]any), "test-version", sink)
	encoded, err := json.Marshal(<-sink)
	if err != nil {
		t.Fatal(err)
	}
	var frame map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &frame); err != nil {
		t.Fatal(err)
	}
	if string(frame["id"]) != "9007199254740993" {
		t.Fatalf("response id = %s", frame["id"])
	}
}

// The fixtures follow validate_initialize and initialize_result in the Rust ACP daemon.
func TestAcpInitializeFixtures(t *testing.T) {
	const success = `{"id":"hello","jsonrpc":"2.0","result":{"_meta":{"ai.beehive":{}},"agentCapabilities":{"loadSession":true,"mcpCapabilities":{"http":true},"promptCapabilities":{"embeddedContext":true,"image":true},"sessionCapabilities":{"close":{},"list":{}}},"agentInfo":{"name":"beehive","title":"Beehive","version":"test-version"},"protocolVersion":1}}`
	cases := []struct{ name, params, received string }{
		{"standard", `{"protocolVersion":1,"clientCapabilities":{}}`, ""},
		{"different-number", `{"protocolVersion":-2.5}`, ""},
		{"missing", `{}`, "undefined"},
		{"string", `{"protocolVersion":"1"}`, "string"},
		{"boolean", `{"protocolVersion":true}`, "boolean"},
		{"null", `{"protocolVersion":null}`, "null"},
		{"object", `{"protocolVersion":{}}`, "object"},
		{"array", `{"protocolVersion":[]}`, "object"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var params map[string]any
			if err := json.Unmarshal([]byte(tc.params), &params); err != nil {
				t.Fatal(err)
			}
			sink := make(AcpFrameSink, 1)
			AcpHandleInitialize("hello", params, "test-version", sink)
			got, err := json.Marshal(<-sink)
			if err != nil {
				t.Fatal(err)
			}
			want := success
			if tc.received != "" {
				want = fmt.Sprintf(`{"error":{"code":-32602,"data":{"_errors":[],"protocolVersion":{"_errors":["Invalid input: expected number, received %s"]}},"message":"Invalid params"},"id":"hello","jsonrpc":"2.0"}`, tc.received)
			}
			if string(got) != want {
				t.Fatalf("got %s, want %s", got, want)
			}
		})
	}
}
