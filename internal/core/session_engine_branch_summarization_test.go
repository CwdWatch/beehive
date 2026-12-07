package core

import (
	"encoding/json"
	"strings"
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

func TestBranchSummaryRequestIncludesPriorBranchSummary(t *testing.T) {
	var entry types.FileEntry
	if err := json.Unmarshal([]byte(`{"type":"branch_summary","id":"s","parentId":null,"timestamp":"2026-01-01T00:00:00Z","fromId":"old","summary":"prior exploration"}`), &entry); err != nil {
		t.Fatal(err)
	}
	stored, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	var canonical types.FileEntry
	if err := json.Unmarshal(stored, &canonical); err != nil {
		t.Fatal(err)
	}
	request, _ := BuildBranchSummaryRequest([]types.FileEntry{canonical}, 10000, nil, false)
	if len(request) != 1 {
		t.Fatalf("request = %#v; stored entry = %s", request, stored)
	}
	var message struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(request[0].Raw, &message); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(message.Content, "[User]: [branch-summary]") || !strings.Contains(message.Content, "prior exploration") {
		t.Fatalf("prior branch summary missing from request: %q", message.Content)
	}
}
