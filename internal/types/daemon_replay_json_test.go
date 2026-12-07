package types

import (
	"encoding/json"
	"testing"
)

func TestDaemonReplayIgnoresCaseVariantFields(t *testing.T) {
	var info DaemonReplayInfo
	raw := `{"status":"complete","toSequence":5,"ToSequence":9,"fromCursor":{"generation":"g","sequence":1,"Sequence":8}}`
	if err := json.Unmarshal([]byte(raw), &info); err != nil {
		t.Fatal(err)
	}
	if info.ToSequence != 5 || info.FromCursor == nil || info.FromCursor.Sequence != 1 {
		t.Fatalf("case-variant unknown fields changed replay info: %+v", info)
	}
}

func TestDaemonResumeCursorIgnoresCaseVariantFields(t *testing.T) {
	var cursor DaemonResumeCursor
	raw := `{"generation":"g","sequence":3,"Sequence":9,"ActiveSessionId":"unknown"}`
	if err := json.Unmarshal([]byte(raw), &cursor); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(cursor)
	if err != nil || string(out) != `{"generation":"g","sequence":3}` {
		t.Fatalf("resume cursor: %s, %v", out, err)
	}
}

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
