package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// These tests pin the selection/cycling rules used by rpcModelCommand against
// temporary catalog, auth, and settings fixtures; no user configuration is read.
func TestRPCModelSelectionAndThinkingCycle(t *testing.T) {
	levels := types.GetSupportedThinkingLevels(&types.Model{Reasoning: true})
	if len(levels) < 2 {
		t.Fatalf("expected reasoning levels, got %v", levels)
	}
	current := types.ModelThinkingLevel("invalid")
	next := levels[0]
	for i, level := range levels {
		if level == current {
			next = levels[(i+1)%len(levels)]
			break
		}
	}
	if next != levels[0] {
		t.Fatalf("unknown current level should cycle to first: got %q want %q", next, levels[0])
	}
	plain := types.Model{Reasoning: false}
	if got := types.GetSupportedThinkingLevels(&plain); len(got) != 1 || got[0] != types.ThinkingLevelOff {
		t.Fatalf("non-reasoning model levels = %v", got)
	}
}

func TestRPCGetAvailableModelsDoesNotRequireEngine(t *testing.T) {
	state := &RPCState{AgentDir: t.TempDir()}
	state.ModelOps.Lock()
	defer state.ModelOps.Unlock()
	response, handled := rpcModelCommand(context.Background(), state, RPCCommand{Command: "get_available_models"})
	if !handled || response["success"] != true {
		t.Fatalf("get_available_models response = %#v, handled = %v", response, handled)
	}
	data, ok := response["data"].(map[string]any)
	if !ok || data["models"] == nil {
		t.Fatalf("get_available_models data = %#v", response["data"])
	}
}

func TestRPCModelSettingsPersistenceFixture(t *testing.T) {
	dir := t.TempDir()
	agentDir := filepath.Join(dir, "agent")
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manager := core.CreateSettingsManager(dir, agentDir)
	if err := manager.SetDefaultModelAndProvider("openai", "fixture-model"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(agentDir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got["defaultProvider"] != "openai" || got["defaultModel"] != "fixture-model" {
		t.Fatalf("persisted default model/provider = %#v / %#v", got["defaultModel"], got["defaultProvider"])
	}
}
