package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestUserMcpEmptyAllowlistSurvivesSettingsSaveAndReload(t *testing.T) {
	config, err := ParseMcpServerConfig([]byte(`{"type":"stdio","command":"fixture","enabledTools":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	initial, err := json.Marshal(struct {
		Servers map[string]McpServerConfig `json:"mcpServers"`
	}{map[string]McpServerConfig{"fixture": config}})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), initial, 0600); err != nil {
		t.Fatal(err)
	}
	manager := CreateSettingsManager(dir, dir)
	if err := manager.SetDefaultProvider("fixture"); err != nil {
		t.Fatal(err)
	}
	reloaded := CreateSettingsManager(dir, dir)
	servers, err := decodeMCPServers(reloaded.GlobalSettings().mcpServers)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := servers["fixture"]
	if !ok || got.EnabledTools == nil || len(got.EnabledTools) != 0 {
		t.Fatalf("reloaded server = %+v, present = %v; want explicit empty allowlist", got, ok)
	}
}
