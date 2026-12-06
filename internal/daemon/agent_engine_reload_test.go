package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestLiveReloadRefreshesMCPSettingsEvenWithInvalidAuth(t *testing.T) {
	dir := t.TempDir()
	writeSettings := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"mcpServers":{"`+name+`":{}}}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeSettings("before")
	_, _, manager, err := core.MCPResourceGating(core.CreateSettingsManager(dir, dir), dir)
	if err != nil {
		t.Fatal(err)
	}
	engine := &AgentSessionEngine{config: AgentEngineConfig{AgentDir: dir}, session: &core.SessionEngine{MCPManager: manager}}
	server := "after"
	writeSettings(server)
	if err := ReloadLiveInputs(engine); err != nil {
		t.Fatal(err)
	}
	if rows := manager.ListStatus(); !slices.ContainsFunc(rows, func(row core.McpServerStatus) bool { return row.Server == server }) {
		t.Fatalf("MCP settings did not reload: %+v", rows)
	}
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	server = "after-error"
	writeSettings(server)
	if err := ReloadLiveInputs(engine); err == nil {
		t.Fatal("invalid MCP auth was not reported")
	}
	if rows := manager.ListStatus(); !slices.ContainsFunc(rows, func(row core.McpServerStatus) bool { return row.Server == server }) {
		t.Fatalf("MCP settings did not refresh after auth error: %+v", rows)
	}
}
