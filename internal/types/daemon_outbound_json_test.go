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
