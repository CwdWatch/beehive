package types

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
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

// The captured Rust session row contains the persisted thread_goal_state payload.
func TestCapturedGoalStateIgnoresCaseMismatchedFields(t *testing.T) {
	f, err := os.Open("testdata/captured-shapes.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if !bytes.Contains(s.Bytes(), []byte(`"customType": "thread_goal_state"`)) {
			continue
		}
		var row struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(s.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		// Serde matches field names exactly, treating this as an unknown field.
		raw := append(append([]byte(nil), row.Data[:len(row.Data)-1]...), []byte(`,"ACTIVE":false}`)...)
		var state GoalState
		if err := json.Unmarshal(raw, &state); err != nil {
			t.Fatal(err)
		}
		if !state.Active {
			t.Fatal("case-mismatched unknown field changed active goal")
		}
		return
	}
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	t.Fatal("captured goal state not found")
}
