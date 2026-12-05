package core

import "testing"

func TestApplyRefinementSnapshotsRestoreUpdatesAndDeletes(t *testing.T) {
	state := EmptyHarnessState()
	local := HarnessScopeLocal
	state.Entries[RefinementKindMemory]["existing"] = HarnessEntry{
		ID: "existing", Kind: RefinementKindMemory, Title: "before", Content: "old", Path: "general",
		Scope: &local, Source: "agent", CreatedAt: "created", UpdatedAt: "updated", Version: 1,
	}
	state.Entries[RefinementKindMemory]["removed"] = HarnessEntry{
		ID: "removed", Kind: RefinementKindMemory, Title: "removed", Content: "keep me", Path: "general",
		Scope: &local, Source: "agent", CreatedAt: "created", UpdatedAt: "updated", Version: 1,
	}
	baseline := EmptyHarnessState()
	for kind, entries := range state.Entries {
		baseline.Entries[kind] = make(map[string]HarnessEntry, len(entries))
		for id, entry := range entries {
			baseline.Entries[kind][id] = cloneHarnessEntry(entry)
		}
	}
	title, content := "after", "new"
	proposal := RefinementProposal{Summary: "change", Edits: []RefinementEdit{
		{Action: RefinementActionUpdate, Kind: RefinementKindMemory, ID: "existing", Title: &title, Content: &content},
		{Action: RefinementActionDelete, Kind: RefinementKindMemory, ID: "removed"},
	}}
	result := ApplyRefinementProposal(&state, proposal, ApplyOptions{ID: "change-1", BaselineState: &baseline})
	if len(result.AppliedEdits) != 2 || !result.AppliedEdits[0].Applied || !result.AppliedEdits[1].Applied {
		t.Fatalf("edits were not applied: %+v", result.AppliedEdits)
	}
	if result.AppliedEdits[0].Before == nil || result.AppliedEdits[0].After == nil || result.AppliedEdits[1].Before == nil || result.AppliedEdits[1].After != nil {
		t.Fatalf("entry snapshots missing: %+v", result.AppliedEdits)
	}

	rollback := RollbackProposal(result)
	rollbackID := "rollback-1"
	rolledBack := ApplyRefinementProposal(&state, rollback, ApplyOptions{ID: rollbackID, Scope: &local})
	if len(rolledBack.AppliedEdits) != 2 || !rolledBack.AppliedEdits[0].Applied || !rolledBack.AppliedEdits[1].Applied {
		t.Fatalf("rollback edits were not applied: %+v", rolledBack.AppliedEdits)
	}
	existing := state.Entries[RefinementKindMemory]["existing"]
	if existing.Title != "before" || existing.Content != "old" {
		t.Fatalf("update was not restored: %+v", existing)
	}
	removed, ok := state.Entries[RefinementKindMemory]["removed"]
	if !ok || removed.Content != "keep me" {
		t.Fatalf("deleted entry was not restored: %+v, exists=%v", removed, ok)
	}
}
