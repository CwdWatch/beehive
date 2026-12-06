package daemon

import (
	"encoding/json"
	"testing"
)

func TestParseLinePreservesNumericParams(t *testing.T) {
	incoming, response := ParseLine(`{"jsonrpc":"2.0","id":1,"method":"example","params":{"value":9007199254740993}}`)
	if response != nil {
		t.Fatalf("ParseLine error: %#v", response)
	}
	got, err := json.Marshal(incoming.Params)
	if err != nil || string(got) != `{"value":9007199254740993}` {
		t.Fatalf("params = %s, error = %v", got, err)
	}
}

func TestParseLineClassifiesValidNonObjectAsInvalidRequest(t *testing.T) {
	for _, line := range []string{`[]`, `null`, `42`, `"text"`} {
		_, response := ParseLine(line)
		if response["error"].(map[string]any)["code"] != INVALID_REQUEST {
			t.Fatalf("ParseLine(%q) error = %#v, want INVALID_REQUEST", line, response)
		}
	}
}

func TestParseLineDistinguishesNullIDNotificationAndPreservesNullParams(t *testing.T) {
	incoming, response := ParseLine(`{"jsonrpc":"2.0","id":null,"method":"","params":null}`)
	if response != nil || incoming.Request || incoming.Method != "" || incoming.Params != nil {
		t.Fatalf("ParseLine returned incoming=%#v response=%#v", incoming, response)
	}
}
