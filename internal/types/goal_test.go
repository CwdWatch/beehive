package types

import (
	"encoding/json"
	"testing"
)

func TestGoalStateSerdeDefaultsAndValidatesStatus(t *testing.T) {
	var got GoalState
	if err := json.Unmarshal([]byte(`{"goalId":null,"unknown":true}`), &got); err != nil {
		t.Fatal(err)
	}
	if want := EmptyGoalState(); got != want {
		t.Fatalf("state = %#v, want %#v", got, want)
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != `{"active":false,"status":"idle","tokensUsed":0,"timeUsedSeconds":0,"continuationsUsed":0}` {
		t.Fatalf("serialized empty state = %s", encoded)
	}
	for _, raw := range []string{`{"status":"unknown"}`, `{"status":null}`, `{"active":null}`, `{"tokensUsed":null}`} {
		if err := json.Unmarshal([]byte(raw), &got); err == nil {
			t.Errorf("accepted invalid state %s", raw)
		}
	}
}
