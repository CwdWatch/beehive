package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCliWebHostLoginURLPreservesExistingQuery(t *testing.T) {
	h := NewCliWebHost("/work", "/agent")
	got := h.LoginURL("https://example.test/login?keep=1", "provider")
	if got != "https://example.test/login?flow=provider&keep=1" {
		t.Fatalf("LoginURL() = %q", got)
	}
}

func TestCliWebHostMcpOAuthConfigUsesGlobalSettings(t *testing.T) {
	cwd, agentDir := t.TempDir(), t.TempDir()
	global := `{"mcpServers":{"custom":{"type":"http","url":"https://global.example.test","clientId":"global"}}}`
	project := `{"mcpServers":{"custom":{"type":"http","url":"https://project.example.test","clientId":"project"}}}`
	if err := os.MkdirAll(filepath.Join(cwd, ".beehive"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "settings.json"), []byte(global), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, ".beehive", "settings.json"), []byte(project), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := NewCliWebHost(cwd, agentDir).mcpOAuthConfig("custom")
	if err != nil {
		t.Fatal(err)
	}
	if got.URL != "https://global.example.test" || got.ClientID == nil || *got.ClientID != "global" {
		t.Fatalf("config=%+v", got)
	}
}
