package daemon

import (
	"encoding/json"
	"testing"
)

func TestLabelStateEmptyAndMissingTargets(t *testing.T) {
	state := NewLabelState(nil)
	state.Record(SessionStoreEntry{Type: "label", Timestamp: "first", Fields: map[string]json.RawMessage{
		"targetId": json.RawMessage(`""`), "label": json.RawMessage(`"empty target"`),
	}})
	state.Record(SessionStoreEntry{Type: "label", Timestamp: "second", Fields: map[string]json.RawMessage{
		"label": json.RawMessage(`"missing target"`),
	}})
	if got := state.Labels[""]; got != "empty target" || state.Timestamps[""] != "first" {
		t.Fatalf("empty target label = %q, timestamp = %q", got, state.Timestamps[""])
	}
	state.Record(SessionStoreEntry{Type: "label", Fields: map[string]json.RawMessage{
		"targetId": json.RawMessage(`""`), "label": json.RawMessage(`null`),
	}})
	if _, ok := state.Labels[""]; ok {
		t.Fatal("null label did not clear empty target")
	}
}
