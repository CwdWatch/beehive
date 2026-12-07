package core

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestSessionManagerEmptyAndAbsentEntryIDs(t *testing.T) {
	var empty, absent types.FileEntry
	if err := json.Unmarshal([]byte(`{"type":"future","id":""}`), &empty); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"type":"future"}`), &absent); err != nil {
		t.Fatal(err)
	}
	m := InMemory(t.TempDir())
	if err := m.appendEntry(absent); err != nil {
		t.Fatal(err)
	}
	if got := m.GetEntryByID(""); got != nil {
		t.Fatalf("absent id matched empty lookup: %#v", got)
	}
	if err := m.appendEntry(empty); err != nil {
		t.Fatal(err)
	}
	if err := m.appendEntry(absent); err != nil {
		t.Fatal(err)
	}
	check := func(stage string) {
		t.Helper()
		got := m.GetEntryByID("")
		if got == nil || got.EntryID() == nil || *got.EntryID() != "" {
			t.Fatalf("%s: empty id lookup = %#v", stage, got)
		}
		if leaf := m.GetLeafID(); leaf == nil || *leaf != "" {
			t.Fatalf("%s: leaf = %v", stage, leaf)
		}
	}
	check("append")
	m.buildIndex()
	check("rebuild")
}
