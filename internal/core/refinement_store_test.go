package core

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRefinementHistoryMergesByIDAndFormatsAppliedEdits(t *testing.T) {
	global := HarnessScopeGlobal
	old := RefinementResult{ID: "same", Summary: "older", Scope: &global}
	newResult := RefinementResult{ID: "same", Summary: "newer"}
	merged := MergeRefinementHistory([]RefinementResult{old}, []RefinementResult{newResult, {ID: "other"}})
	if len(merged) != 2 || merged[0].ID != "other" || merged[1].Summary != "newer" || merged[1].Scope == nil || *merged[1].Scope != global {
		t.Fatalf("unexpected merged history: %+v", merged)
	}
	entry := testStoreEntry("memory-a", &global)
	body := FormatRefinementNoticeBody(RefinementResult{
		Summary: "completed", AppliedEdits: []AppliedRefinementEdit{{Action: RefinementActionUpdate, Kind: RefinementKindMemory, ID: entry.ID, Applied: true, After: &entry}},
	})
	if !strings.Contains(body, "- update memory [global:memory-a] memory-a: content") {
		t.Fatalf("notice omitted the applied edit: %s", body)
	}
}

func testStoreEntry(id string, scope *HarnessScope) HarnessEntry {
	return HarnessEntry{ID: id, Kind: RefinementKindMemory, Title: id, Content: "content", Path: "general", Scope: scope, Reference: map[string]any{}, Arguments: map[string]any{}, Metadata: map[string]any{}, Version: 1}
}

func TestWorkflowAndDeleteHarnessEntries(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harness")
	scope := HarnessScopeGlobal
	state := EmptyHarnessState()
	state.Entries[RefinementKindMemory]["m"] = testStoreEntry("m", &scope)
	state.Entries[RefinementKindMemory]["m"] = func() HarnessEntry { e := state.Entries[RefinementKindMemory]["m"]; e.Version = 4; return e }()
	if _, err := SaveHarnessState(dir, state); err != nil {
		t.Fatal(err)
	}
	rows, err := ReadWorkflowMemories(dir, scope)
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows %v err %v", rows, err)
	}
	rows[0].Title = "updated"
	if _, err = ApplyWorkflowMemories(dir, scope, rows); err != nil {
		t.Fatal(err)
	}
	if _, err = ApplyWorkflowMemories(dir, scope, rows); err == nil {
		t.Fatal("stale rewrite succeeded")
	}
	entries, err := ReadHarnessEntries(dir, scope)
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries %v err %v", entries, err)
	}
	if entries[0]["title"] != "updated" {
		t.Fatalf("entry not updated: %v", entries[0])
	}
	stale := map[string]any{}
	for k, v := range entries[0] {
		stale[k] = v
	}
	stale["title"] = "stale"
	if err = DeleteHarnessEntryFromStore(dir, stale); err == nil {
		t.Fatal("stale delete succeeded")
	}
	if err = DeleteHarnessEntryFromStore(dir, entries[0]); err != nil {
		t.Fatal(err)
	}
	entries, err = ReadHarnessEntries(dir, scope)
	if err != nil || len(entries) != 0 {
		t.Fatalf("entries %v err %v", entries, err)
	}
}
