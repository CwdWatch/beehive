package core

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestCollectEntriesForBranchSummaryUsesWireEntryFields(t *testing.T) {
	entry := func(id string, parent *string) types.FileEntry {
		fields := types.NewOrderedObject()
		idRaw, _ := json.Marshal(id)
		parentRaw, _ := json.Marshal(parent)
		fields.Set("type", json.RawMessage(`"message"`))
		fields.Set("id", idRaw)
		fields.Set("parentId", parentRaw)
		fields.Set("message", json.RawMessage(`{"role":"user","content":"branch"}`))
		return types.FileEntry{Type: "message", ID: id, ParentID: parent, Fields: fields}
	}
	u1 := "u1"
	entries := []types.FileEntry{
		entry("u1", nil),
		entry("a1", &u1),
		entry("u2", ptrBranchID("a1")),
		entry("u3", &u1),
	}
	result := CollectEntriesForBranchSummary(entries, ptrBranchID("u2"), "u3")
	if result.CommonAncestorID == nil || *result.CommonAncestorID != "u1" {
		t.Fatalf("common ancestor = %v, want u1", result.CommonAncestorID)
	}
	if len(result.Entries) != 2 || result.Entries[0].ID != "a1" || result.Entries[1].ID != "u2" {
		t.Fatalf("old branch entries = %#v, want [a1, u2]", result.Entries)
	}
}

func ptrBranchID(id string) *string { return &id }
