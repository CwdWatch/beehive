package types

import (
	"encoding/json"
	"testing"
)

func TestDaemonReplayInfoWire(t *testing.T) {
	valid := `{"status":"unavailable","fromSequence":1,"toSequence":5,"fromCursor":{"generation":"g","sequence":1},"toCursor":{"generation":"g","sequence":5},"reason":"event_replay_not_available"}`
	var info DaemonReplayInfo
	if err := json.Unmarshal([]byte(valid), &info); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(info)
	if err != nil || string(out) != valid {
		t.Fatalf("round trip: %s, %v", out, err)
	}
	for _, raw := range []string{`{}`, `{"status":"other","toSequence":0}`, `{"status":null,"toSequence":0}`, `{"status":"complete","toSequence":null}`, `{"status":"complete","toSequence":0,"fromCursor":{"generation":"g"}}`} {
		if err := json.Unmarshal([]byte(raw), &info); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
