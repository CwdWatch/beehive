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

func TestSessionActionOmitsEmptyProvenance(t *testing.T) {
	data, err := json.Marshal(SessionActionSnapshot{Steering: []string{}, FollowUps: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"queuedCount":0,"steering":[],"followUps":[]}` {
		t.Fatalf("snapshot JSON: %s", data)
	}
}
