package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestSavedSessionFactoryCountRespectsOptIn(t *testing.T) {
	agentDir := t.TempDir()
	sessions := filepath.Join(agentDir, "sessions")
	if err := os.MkdirAll(sessions, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sessions, "one.jsonl")
	if err := os.WriteFile(path, []byte(`{"type":"session","id":"one","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/tmp"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	artifact, ok := SessionArtifactDir(path, "one")
	if !ok {
		t.Fatal("no artifact directory")
	}
	state := core.EmptyHarnessState()
	state.Entries[core.RefinementKindFactory]["flow"] = core.HarnessEntry{ID: "flow", Kind: core.RefinementKindFactory}
	if _, err := core.SaveHarnessState(core.GetLocalHarnessStateDir(artifact), state); err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{false, true} {
		if enabled {
			if err := os.WriteFile(filepath.Join(agentDir, "settings.json"), []byte(`{"factory":{"enabled":true}}`), 0600); err != nil {
				t.Fatal(err)
			}
		}
		var streamed []map[string]any
		result, err := ScanSavedSessionsForAgent(sessions, agentDir, nil, nil, nil, "id", nil, func(frame map[string]any) bool {
			if frame["type"] == "session_list_item" {
				row, ok := frame["session"].(savedSessionRowJSON)
				if !ok {
					t.Fatalf("unexpected streamed row: %#v", frame["session"])
				}
				streamed = append(streamed, map[string]any(row))
			}
			return true
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Sessions) != 1 || len(streamed) != 1 {
			t.Fatalf("rows = %#v streamed = %#v", result.Sessions, streamed)
		}
		for _, row := range []map[string]any{result.Sessions[0], streamed[0]} {
			count, present := row["factorySpecs"]
			if present != enabled || enabled && count != 1 {
				t.Fatalf("enabled=%v: row=%#v", enabled, row)
			}
		}
	}
}
