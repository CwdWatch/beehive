package daemon

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/workerdescriptors"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestSavedSessionListUsesResidentCreateScope(t *testing.T) {
	agentDir := t.TempDir()
	sessions := t.TempDir()
	for _, row := range []struct{ id, cwd string }{{"matching", "/project"}, {"other", "/other"}} {
		data := `{"type":"session","id":"` + row.id + `","timestamp":"2026-01-01T00:00:00.000Z","cwd":"` + row.cwd + `"}` + "\n"
		if err := os.WriteFile(filepath.Join(sessions, row.id+".jsonl"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	descriptor := filepath.Join(agentDir, "daemon-workers", "socket", "descriptor.json")
	data, err := json.Marshal(map[string]any{"createCommand": map[string]string{"cwd": "/project", "sessionDir": sessions}})
	if err != nil {
		t.Fatal(err)
	}
	if err := workerdescriptors.Write(descriptor, data); err != nil {
		t.Fatal(err)
	}
	registry := NewSessionRegistry()
	registry.Insert(&ResidentWorker{WorkerID: "worker", DescriptorPath: descriptor})
	s := &Supervisor{registry: registry, options: SupervisorOptions{AgentDir: agentDir}}
	response := s.HandleSavedSessionList("list", DaemonCommand{Payload: json.RawMessage(`{"activeSessionId":"worker","scope":"current"}`)}, nil)
	rows, ok := response.Data.(SavedSessionListResult)
	if !response.Success || !ok || len(rows.Sessions) != 1 || rows.Sessions[0]["id"] != "matching" {
		t.Fatalf("saved sessions = %#v, want only the matching scoped session", response)
	}
}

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
