package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestMCPAddUsesProvidedServerName(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(EnvAgentDir, dir)
	if code := RunMCPManagementCommand([]string{"add", "example", "--url", "https://example.com"}); code != 0 {
		t.Fatalf("add returned %d", code)
	}
	data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Servers map[string]MCPHTTPConfig `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	want := map[string]MCPHTTPConfig{"example": {Type: "http", URL: "https://example.com/"}}
	if len(settings.Servers) != 1 || settings.Servers["example"] != want["example"] {
		t.Fatalf("servers = %#v, want %#v", settings.Servers, want)
	}
}
