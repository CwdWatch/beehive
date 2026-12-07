package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestLoadHarnessStateSkipsInvalidRecordsIndependently(t *testing.T) {
	dir := t.TempDir()
	state := EmptyHarnessState()
	state.Entries[RefinementKindMemory]["valid"] = testStoreEntry("valid", nil)
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	entries := document["entries"].(map[string]any)
	entries["prompt"] = "invalid kind collection"
	memories := entries["memory"].(map[string]any)
	memories["missing"] = map[string]any{"id": "missing"}
	invalid := testStoreEntry("invalid", nil)
	invalid.Kind = "unknown"
	memories["invalid"] = invalid
	document["refinements"] = []any{map[string]any{"id": "incomplete"}}
	data, err = json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(GetHarnessStatePath(dir), data, 0600); err != nil {
		t.Fatal(err)
	}
	loaded := LoadHarnessState(dir, HarnessScopeLocal)
	if len(loaded.Entries[RefinementKindMemory]) != 1 || loaded.Entries[RefinementKindMemory]["valid"].ID != "valid" || len(loaded.Refinements) != 0 {
		t.Fatalf("unexpected loaded state: %+v", loaded)
	}
}

func TestLoadHarnessStateSkipsRefinementsWithNullChanges(t *testing.T) {
	dir := t.TempDir()
	data := []byte(`{"refinements":[{"id":"bad","trigger":"test","changes":[null],"evidence":"","outcome":"","created_at":"now"},{"id":"good","trigger":"test","changes":["updated"],"evidence":"","outcome":"","created_at":"now"}]}`)
	if err := os.WriteFile(GetHarnessStatePath(dir), data, 0600); err != nil {
		t.Fatal(err)
	}
	got := LoadHarnessState(dir, HarnessScopeLocal).Refinements
	if len(got) != 1 || got[0].ID != "good" {
		t.Fatalf("expected only valid refinement, got %+v", got)
	}
}

func TestWorkflowMemoryRewriteRejectsMissingRequiredFields(t *testing.T) {
	dir := t.TempDir()
	state := EmptyHarnessState()
	entry := testStoreEntry("memory", nil)
	entry.Version = 0
	state.Entries[RefinementKindMemory][entry.ID] = entry
	path, err := SaveHarnessState(dir, state)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	output := []map[string]any{{"scope": "local", "id": "memory", "title": "changed", "content": "content", "path": "general"}}
	if _, err := ApplyWorkflowMemories(dir, HarnessScopeLocal, output); err == nil {
		t.Fatal("accepted rewrite missing version")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("state changed: %v", err)
	}
}

func TestWorkflowMemoryRewriteNormalizesNestedNumbersAndPreservesOrder(t *testing.T) {
	dir := t.TempDir()
	path := GetHarnessStatePath(dir)
	original := `{"extra":{"z":1e2,"a":[-0,18446744073709551616,1.2300]},"entries":{"memory":{"m":{"id":"m","kind":"memory","title":"old","content":"old","path":"old","version":1,"unknown":{"z":3.000,"a":2}}}},"refinements":[]}`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := ApplyWorkflowMemories(dir, HarnessScopeLocal, []WorkflowMemory{{Scope: HarnessScopeLocal, ID: "m", Version: 1, Title: "new", Content: "new", Path: "new"}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, got); err != nil {
		t.Fatal(err)
	}
	want := `{"extra":{"z":100.0,"a":[-0.0,1.8446744073709552e+19,1.23]},"entries":{"memory":{"m":{"id":"m","kind":"memory","title":"new","content":"new","path":"new","version":2,"unknown":{"z":3.0,"a":2}}}},"refinements":[]}`
	if compact.String() != want {
		t.Fatalf("got %s; want %s", compact.String(), want)
	}
}

func TestWorkflowRejectsUnrepresentableNumberBeforeRewrite(t *testing.T) {
	dir := t.TempDir()
	path := GetHarnessStatePath(dir)
	original := []byte(`{"entries":{"memory":{"m":{"id":"m","kind":"memory","title":"old","scope":1e400,"content":"old","path":"old","version":1}}},"refinements":[]}`)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadHarnessEntries(dir, HarnessScopeLocal); err == nil {
		t.Fatal("read accepted an unrepresentable number")
	}
	_, err := ApplyWorkflowMemories(dir, HarnessScopeLocal, []WorkflowMemory{{Scope: HarnessScopeLocal, ID: "m", Version: 1, Title: "new", Content: "new", Path: "new"}})
	if err == nil {
		t.Fatal("rewrite accepted an unrepresentable number")
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, original) {
		t.Fatalf("state changed: %v", err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("unexpected backup or files: %v, %v", files, err)
	}
}

func TestWorkflowMemoryReadAndVersionedRewrite(t *testing.T) {
	dir := t.TempDir()
	state := EmptyHarnessState()
	global := HarnessScopeGlobal
	state.Entries[RefinementKindMemory]["memory-a"] = HarnessEntry{
		ID: "memory-a", Kind: RefinementKindMemory, Title: "Original", Content: "stored text", Path: "general",
		Scope: &global, Metadata: map[string]any{"kept": true}, Version: 4,
	}
	path, err := SaveHarnessState(dir, state)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	memories, err := ReadWorkflowMemories(dir, global)
	if err != nil || len(memories) != 1 || memories[0].Version != 4 || memories[0].Title != "Original" {
		t.Fatalf("unexpected workflow memories: %+v, %v", memories, err)
	}
	memories[0].Title = "Revised"
	memories[0].Content = "revised text"
	backup, err := ApplyWorkflowMemories(dir, global, memories)
	if err != nil || backup == "" {
		t.Fatalf("workflow rewrite failed: backup=%q err=%v", backup, err)
	}
	backupBytes, err := os.ReadFile(backup)
	if err != nil || string(backupBytes) != string(before) {
		t.Fatalf("backup does not preserve the original file: %v", err)
	}
	updated := LoadHarnessState(dir, global).Entries[RefinementKindMemory]["memory-a"]
	if updated.Title != "Revised" || updated.Content != "revised text" || updated.Version != 5 || updated.Metadata["kept"] != true {
		t.Fatalf("rewrite changed the wrong fields: %+v", updated)
	}
	current, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	memories[0].Version = 4
	memories[0].Title = "Stale"
	if _, err := ApplyWorkflowMemories(dir, global, memories); err == nil {
		t.Fatal("stale workflow memory was accepted")
	}
	unchanged, err := os.ReadFile(path)
	if err != nil || string(unchanged) != string(current) {
		t.Fatalf("stale rewrite changed the state file: %v", err)
	}
}

func TestDeleteHarnessEntryChecksSnapshotAndPreservesOtherData(t *testing.T) {
	dir := t.TempDir()
	state := EmptyHarnessState()
	local := HarnessScopeLocal
	state.Entries[RefinementKindMemory]["selected"] = testStoreEntry("selected", &local)
	prompt := testStoreEntry("other", &local)
	prompt.Kind = RefinementKindPrompt
	state.Entries[RefinementKindPrompt]["other"] = prompt
	path, err := SaveHarnessState(dir, state)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	document["extra"] = "preserve"
	entries := document["entries"].(map[string]any)
	memories := entries["memory"].(map[string]any)
	memories["selected"].(map[string]any)["pluginField"] = "preserve"
	data, err = json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	rows, err := ReadHarnessEntries(dir, HarnessScopeGlobal)
	if err != nil || len(rows) != 2 {
		t.Fatalf("read harness entries: rows=%v err=%v", rows, err)
	}
	var selected map[string]any
	for _, row := range rows {
		if row["id"] == "selected" {
			selected = row
		}
	}
	if selected == nil || selected["pluginField"] != "preserve" {
		t.Fatalf("unknown entry field was lost: %v", selected)
	}
	stale := make(map[string]any, len(selected))
	for key, value := range selected {
		stale[key] = value
	}
	stale["title"] = "stale title"
	if err := DeleteHarnessEntryFromStore(dir, stale); err == nil {
		t.Fatal("changed snapshot was deleted")
	}
	if err := DeleteHarnessEntryFromStore(dir, selected); err != nil {
		t.Fatal(err)
	}
	if state := LoadHarnessState(dir, local); len(state.Entries[RefinementKindMemory]) != 0 || len(state.Entries[RefinementKindPrompt]) != 1 {
		t.Fatalf("delete changed unrelated entries: %+v", state.Entries)
	}
	var after map[string]any
	data, err = os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &after) != nil || after["extra"] != "preserve" {
		t.Fatalf("unknown document data was lost: %v", err)
	}
}

func TestDeleteHarnessEntryNormalizesRemainingJSON(t *testing.T) {
	dir := t.TempDir()
	path := GetHarnessStatePath(dir)
	input := `{"entries":{"memory":{"selected":{"kind":"memory","id":"selected","title":"selected","content":"content"}}},"extra":{"number":1e+00,"text":"\u00e9"}}`
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	rows, err := ReadHarnessEntries(dir, HarnessScopeLocal)
	if err != nil || len(rows) != 1 {
		t.Fatalf("read harness entries: rows=%v err=%v", rows, err)
	}
	if err := DeleteHarnessEntryFromStore(dir, rows[0]); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"entries\": {\n    \"memory\": {}\n  },\n  \"extra\": {\n    \"number\": 1.0,\n    \"text\": \"é\"\n  }\n}\n"
	if string(data) != want {
		t.Fatalf("unexpected state after deletion:\n%s\nwant:\n%s", data, want)
	}
}

func TestUpdateHarnessStateAbortsAndWritesThroughStateSymlink(t *testing.T) {
	targetDir := t.TempDir()
	aliasDir := t.TempDir()
	state := EmptyHarnessState()
	local := HarnessScopeLocal
	state.Entries[RefinementKindMemory]["entry"] = testStoreEntry("entry", &local)
	targetPath, err := SaveHarnessState(targetDir, state)
	if err != nil {
		t.Fatal(err)
	}
	aliasPath := GetHarnessStatePath(aliasDir)
	if err := os.Symlink(targetPath, aliasPath); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = TryUpdateHarnessState(aliasDir, local, func(state *HarnessState) (struct{}, error) {
		entry := state.Entries[RefinementKindMemory]["entry"]
		entry.Title = "not persisted"
		state.Entries[RefinementKindMemory]["entry"] = entry
		return struct{}{}, errors.New("reject")
	})
	if err == nil {
		t.Fatal("rejected update succeeded")
	}
	afterAbort, err := os.ReadFile(targetPath)
	if err != nil || string(afterAbort) != string(before) {
		t.Fatalf("rejected update persisted: %v", err)
	}
	result, written, err := UpdateHarnessState(aliasDir, local, func(state *HarnessState) string {
		entry := state.Entries[RefinementKindMemory]["entry"]
		entry.Title = "updated"
		state.Entries[RefinementKindMemory]["entry"] = entry
		return "result"
	})
	if err != nil || result != "result" || written != targetPath {
		t.Fatalf("locked update failed: result=%q path=%q err=%v", result, written, err)
	}
	if info, err := os.Lstat(aliasPath); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("state symlink was replaced: %v", err)
	}
	if got := LoadHarnessState(aliasDir, local).Entries[RefinementKindMemory]["entry"].Title; got != "updated" {
		t.Fatalf("update was not persisted through the symlink: %q", got)
	}
}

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

func TestSaveHarnessStateUsesCamelCaseRefinementHistoryAndPrivateEmptyMaps(t *testing.T) {
	dir := t.TempDir()
	state := EmptyHarnessState()
	state.Entries[RefinementKindMemory]["memory"] = HarnessEntry{ID: "memory", Kind: RefinementKindMemory, Title: "title", Content: "content", Path: "general"}
	state.Refinements = []HarnessRefinementEvent{{ID: "event", CreatedAt: "created"}}
	path, err := SaveHarnessState(dir, state)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, `"reference": {}`) || !strings.Contains(text, `"arguments": {}`) || !strings.Contains(text, `"metadata": {}`) || !strings.Contains(text, `"created_at": "created"`) {
		t.Fatalf("empty maps were not serialized as objects: %s", text)
	}
}

func testStoreEntry(id string, scope *HarnessScope) HarnessEntry {
	return HarnessEntry{ID: id, Kind: RefinementKindMemory, Title: id, Content: "content", Path: "general", Scope: scope, Reference: map[string]any{}, Arguments: map[string]any{}, Metadata: map[string]any{}, Version: 1}
}

func TestDeleteHarnessEntryPreservesDocumentFieldOrder(t *testing.T) {
	dir := t.TempDir()
	path := GetHarnessStatePath(dir)
	before := `{"z_top":{"z":1,"a":2},"entries":{"z_kind":{"z":0,"a":1},"memory":{"z_id":{"kind":"memory","id":"z_id","title":"keep","content":"keep","z_extra":{"z":1,"a":2}},"selected":{"kind":"memory","id":"selected","title":"delete","content":"delete"},"a_id":{"kind":"memory","id":"a_id","title":"keep","content":"keep"}},"a_kind":{}},"schema":1,"refinements":[],"a_top":true}`
	if err := os.WriteFile(path, []byte(before), 0600); err != nil {
		t.Fatal(err)
	}
	rows, err := ReadHarnessEntries(dir, HarnessScopeLocal)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row["id"] == "selected" {
			if err := DeleteHarnessEntryFromStore(dir, row); err != nil {
				t.Fatal(err)
			}
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, got); err != nil {
		t.Fatal(err)
	}
	want := `{"z_top":{"z":1,"a":2},"entries":{"z_kind":{"z":0,"a":1},"memory":{"z_id":{"kind":"memory","id":"z_id","title":"keep","content":"keep","z_extra":{"z":1,"a":2}},"a_id":{"kind":"memory","id":"a_id","title":"keep","content":"keep"}},"a_kind":{}},"schema":1,"refinements":[],"a_top":true}`
	if compact.String() != want {
		t.Fatalf("unexpected delete:\n%s", compact.String())
	}
}

func TestWorkflowMemoryRewritePreservesDocumentFieldOrder(t *testing.T) {
	dir := t.TempDir()
	path := GetHarnessStatePath(dir)
	before := `{"z_top":{"z":1,"a":2},"entries":{"z_kind":{"z":0,"a":1},"memory":{"z_id":{"z_extra":{"z":1,"a":2},"id":"z_id","kind":"memory","title":"old","content":"old","path":"old","version":1,"a_extra":true}},"a_kind":{}},"schema":1,"refinements":[],"a_top":true}`
	if err := os.WriteFile(path, []byte(before), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := ApplyWorkflowMemories(dir, HarnessScopeLocal, []WorkflowMemory{{Scope: HarnessScopeLocal, ID: "z_id", Version: 1, Title: "new", Content: "new", Path: "new"}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, got); err != nil {
		t.Fatal(err)
	}
	want := `{"z_top":{"z":1,"a":2},"entries":{"z_kind":{"z":0,"a":1},"memory":{"z_id":{"z_extra":{"z":1,"a":2},"id":"z_id","kind":"memory","title":"new","content":"new","path":"new","version":2,"a_extra":true}},"a_kind":{}},"schema":1,"refinements":[],"a_top":true}`
	if compact.String() != want {
		t.Fatalf("unexpected rewrite:\n%s", compact.String())
	}
}
