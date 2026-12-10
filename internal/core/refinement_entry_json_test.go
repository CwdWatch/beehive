package core

import (
	"encoding/json"
	"strings"
	"testing"
)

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
