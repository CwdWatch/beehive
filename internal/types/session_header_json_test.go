package types

import (
	"encoding/json"
	"testing"
)

func TestSessionHeaderValidationAndUnknownRoundTrip(t *testing.T) {
	in := []byte(`{"id":"session-1","timestamp":"t","cwd":"/tmp","future":{"x":1}}`)
	var header SessionHeader
	if err := json.Unmarshal(in, &header); err != nil {
		t.Fatal(err)
	}
	if header.ID != "session-1" || len(header.Rest.Keys) != 1 || header.Rest.Keys[0] != "future" {
		t.Fatalf("header=%+v", header)
	}
	out, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err = json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("round-trip fields=%v", got)
	}
	for _, id := range []string{"", ".", "..", "../outside", "a\\\\b", "a:b"} {
		var invalid SessionHeader
		if err = json.Unmarshal([]byte(`{"id":"`+id+`","timestamp":"t","cwd":"/tmp"}`), &invalid); err == nil {
			t.Errorf("accepted invalid session id %q", id)
		}
	}
}
