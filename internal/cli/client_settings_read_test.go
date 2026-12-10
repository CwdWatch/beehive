package cli

import (
	"github.com/csmoke66/beehive/internal/core"
	"path/filepath"
	"testing"
)

func TestHarnessEntriesUsesSessionLogLocation(t *testing.T) {
	root := t.TempDir()
	agent := filepath.Join(root, "agent")
	log := "session"
	store := filepath.Join(agent, "session-artifacts", "session", "harness")
	_, _, err := core.UpdateHarnessState(store, core.HarnessScopeLocal, func(state *core.HarnessState) bool {
		state.Entries[core.RefinementKindMemory]["one"] = core.HarnessEntry{ID: "one", Kind: core.RefinementKindMemory, Title: "Fixture title", Content: "Fixture content"}
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := NewCliClientSettings(root, agent).HarnessEntries(&log)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0]["id"] != "one" || rows[0]["scope"] != "local" {
		t.Fatalf("rows = %#v", rows)
	}
	stale := rows[0]
	_, _, err = core.UpdateHarnessState(store, core.HarnessScopeLocal, func(state *core.HarnessState) bool {
		entry := state.Entries[core.RefinementKindMemory]["one"]
		entry.Title = "Updated"
		state.Entries[core.RefinementKindMemory]["one"] = entry
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := NewCliClientSettings(root, agent).DeleteHarnessEntry(&log, stale); err == nil {
		t.Fatal("deleted a changed entry")
	}
	rows, err = NewCliClientSettings(root, agent).HarnessEntries(&log)
	if err != nil || len(rows) != 1 {
		t.Fatalf("after stale delete: %#v, %v", rows, err)
	}
	if err := NewCliClientSettings(root, agent).DeleteHarnessEntry(&log, rows[0]); err != nil {
		t.Fatal(err)
	}
	rows, err = NewCliClientSettings(root, agent).HarnessEntries(&log)
	if err != nil || len(rows) != 0 {
		t.Fatalf("after delete: %#v, %v", rows, err)
	}
}
