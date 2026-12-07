package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestMCPMutationRespectsSettingsWriterLock(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(EnvAgentDir, dir)
	storage := core.NewFileSettingsStorage(dir, dir)
	var status int
	err := storage.WithLock(core.SettingsScopeGlobal, func(*string) *string {
		status = RunMCPManagementCommand([]string{"add", "sample", "--url", "https://example.invalid"})
		content := `{"theme":"new"}`
		return &content
	})
	if err != nil {
		t.Fatal(err)
	}
	if status == 0 {
		t.Fatal("MCP mutation succeeded while another settings writer held the lock")
	}
	data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if string(got["theme"]) != `"new"` {
		t.Fatalf("ordinary update lost: %s", data)
	}
	if status = RunMCPManagementCommand([]string{"add", "sample", "--url", "https://example.invalid"}); status != 0 {
		t.Fatal("MCP mutation failed after lock release")
	}
	data, err = os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if string(got["theme"]) != `"new"` || len(got["mcpServers"]) == 0 {
		t.Fatalf("updates not preserved: %s", data)
	}
}
