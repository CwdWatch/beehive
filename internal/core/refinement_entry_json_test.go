package core

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestLoadHarnessStateRejectsOutOfRangeJSONNumbers(t *testing.T) {
	for _, tc := range []struct {
		name      string
		value     string
		wantEntry bool
	}{
		{"large integer converts to float", `18446744073709551616`, true},
		{"overflowing float", `1e400`, false},
		{"overflow hidden by duplicate key", `1e400,"n":1`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			fixture := `{"entries":{"memory":{"m":{"id":"m","kind":"memory","title":"t","content":"c","path":"p","reference":{"z":0,"n":` + tc.value + `},"arguments":{},"metadata":{},"source":"test","created_at":"now","updated_at":"now","version":1}}}}`
			if err := os.WriteFile(GetHarnessStatePath(dir), []byte(fixture), 0600); err != nil {
				t.Fatal(err)
			}
			state := LoadHarnessState(dir, HarnessScopeLocal)
			_, found := state.Entries[RefinementKindMemory]["m"]
			if found != tc.wantEntry {
				t.Fatalf("entry present = %v, want %v", found, tc.wantEntry)
			}
		})
	}
}

func TestRefinementUpdatePreservesUnchangedEntryJSONOrder(t *testing.T) {
	var entry HarnessEntry
	if err := json.Unmarshal([]byte(`{"metadata":{"z":1,"a":{"y":2,"b":3}},"reference":{"z":1,"a":2},"arguments":{"z":1,"a":2}}`), &entry); err != nil {
		t.Fatal(err)
	}
	entry.ID = "m1"
	entry.Kind = RefinementKindMemory
	state := EmptyHarnessState()
	state.Entries[RefinementKindMemory]["m1"] = entry
	title := "updated"
	result := ApplyRefinementProposal(&state, RefinementProposal{Edits: []RefinementEdit{{Action: RefinementActionUpdate, Kind: RefinementKindMemory, ID: "m1", Title: &title, Content: &title}}}, ApplyOptions{})
	if !result.AppliedEdits[0].Applied {
		t.Fatalf("update not applied: %+v", result.AppliedEdits[0])
	}
	data, err := json.Marshal(state.Entries[RefinementKindMemory]["m1"])
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"metadata":{"z":1,"a":{"y":2,"b":3}}`, `"reference":{"z":1,"a":2}`, `"arguments":{"z":1,"a":2}`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("missing %s in %s", want, data)
		}
	}
}

// Based on the Rust refinement state_round_trips_and_degrades_gracefully entry fixture.
func TestHarnessEntryPreservesNestedJSONOrderOnUpdate(t *testing.T) {
	dir := t.TempDir()
	fixture := `{"schema":1,"entries":{"memory":{"m1":{"id":"m1","kind":"memory","title":"Entry m1","content":"a fact","path":"/h/m1","scope":"global","reference":{"z":1,"a":{"y":2,"b":3}},"arguments":{"z":[{"y":1,"a":2}],"a":0},"metadata":{"z":1,"a":2},"source":"test","created_at":"2024-01-01T00:00:00.000Z","updated_at":"2024-01-01T00:00:00.000Z","version":1}}},"refinements":[]}`
	if err := os.WriteFile(GetHarnessStatePath(dir), []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	_, path, err := UpdateHarnessState(dir, HarnessScopeGlobal, func(state *HarnessState) bool {
		entry := state.Entries[RefinementKindMemory]["m1"]
		entry.Title = "updated"
		entry.Metadata["new"] = true
		state.Entries[RefinementKindMemory]["m1"] = entry
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{`"reference": {
          "z": 1,
          "a": {
            "y": 2,
            "b": 3`, `"arguments": {
          "z": [
            {
              "y": 1,
              "a": 2`, `"metadata": {
          "z": 1,
          "a": 2,
          "new": true`} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing ordered fields %s in %s", want, text)
		}
	}
}

func TestHarnessEntryPreservesNestedNumbersOnUpdate(t *testing.T) {
	dir := t.TempDir()
	fixture := `{"schema":1,"entries":{"memory":{"m1":{"id":"m1","kind":"memory","title":"Entry","content":"fact","path":"/h/m1","scope":"global","reference":{"nested":[18446744073709551615,-9223372036854775808,1.0]},"arguments":{"value":9007199254740993},"metadata":{"value":1e+20},"source":"test","created_at":"2024-01-01T00:00:00.000Z","updated_at":"2024-01-01T00:00:00.000Z","version":1}}},"refinements":[]}`
	if err := os.WriteFile(GetHarnessStatePath(dir), []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	_, path, err := UpdateHarnessState(dir, HarnessScopeGlobal, func(state *HarnessState) bool {
		entry := state.Entries[RefinementKindMemory]["m1"]
		entry.Title = "updated"
		state.Entries[RefinementKindMemory]["m1"] = entry
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"18446744073709551615", "-9223372036854775808", "1.0", "9007199254740993", "1e+20"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("missing number %s in %s", want, data)
		}
	}
}

func TestHarnessEntryNormalizesNumbersOnUpdate(t *testing.T) {
	dir := t.TempDir()
	fixture := `{"schema":1,"entries":{"memory":{"m1":{"id":"m1","kind":"memory","title":"Entry","content":"fact","path":"/h/m1","scope":"global","reference":{"z":[1e+00,-0,18446744073709551615],"a":{"n":1.2300}},"arguments":{"n":-0.0},"metadata":{"n":1E-05},"source":"test","created_at":"2024-01-01T00:00:00.000Z","updated_at":"2024-01-01T00:00:00.000Z","version":1}}},"refinements":[]}`
	if err := os.WriteFile(GetHarnessStatePath(dir), []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	_, path, err := UpdateHarnessState(dir, HarnessScopeGlobal, func(state *HarnessState) bool {
		entry := state.Entries[RefinementKindMemory]["m1"]
		entry.Title = "updated"
		state.Entries[RefinementKindMemory]["m1"] = entry
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "schema": 1,
  "entries": {
    "prompt": {},
    "memory": {
      "m1": {
        "id": "m1",
        "kind": "memory",
        "title": "updated",
        "content": "fact",
        "path": "/h/m1",
        "scope": "global",
        "reference": {
          "z": [
            1.0,
            -0.0,
            18446744073709551615
          ],
          "a": {
            "n": 1.23
          }
        },
        "arguments": {
          "n": -0.0
        },
        "metadata": {
          "n": 0.00001
        },
        "source": "test",
        "created_at": "2024-01-01T00:00:00.000Z",
        "updated_at": "2024-01-01T00:00:00.000Z",
        "version": 1
      }
    },
    "skill": {},
    "subagent": {},
    "factory": {}
  },
  "refinements": []
}
`
	if string(data) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", data, want)
	}
}
