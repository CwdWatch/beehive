package daemon

import (
	"encoding/json"
	"testing"
)

func TestMessageTextJoinsTextBlocks(t *testing.T) {
	got := MessageText(json.RawMessage(`{"role":"user","content":[{"type":"text","text":"hello "},{"type":"image"},{"type":"text","text":"world"}]}`))
	if got != "hello  world" {
		t.Fatalf("MessageText()=%q", got)
	}
}

func TestMessageTimestampMSUsesExactKeyAndUnsignedInteger(t *testing.T) {
	for _, raw := range []string{`{"Timestamp":1}`, `{"timestamp":null}`, `{"timestamp":-1}`, `{"timestamp":1.5}`} {
		if got := MessageTimestampMS(json.RawMessage(raw)); got != nil {
			t.Errorf("timestamp parsed from %s: %d", raw, *got)
		}
	}
	const want = uint64(9007199254740993)
	if got := MessageTimestampMS(json.RawMessage(`{"timestamp":9007199254740993}`)); got == nil || *got != want {
		t.Fatalf("timestamp = %v, want %d", got, want)
	}
}

func TestSessionActionOmitsEmptyProvenance(t *testing.T) {
	data, err := json.Marshal(SessionActionSnapshot{Steering: []string{}, FollowUps: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"queuedCount":0,"steering":[],"followUps":[]}` {
		t.Fatalf("snapshot JSON: %s", data)
	}
}
