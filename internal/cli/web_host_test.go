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

func TestCliWebHostMcpOAuthConfigReadsServerSettings(t *testing.T) {
	dir := t.TempDir()
	raw := `{"mcpServers":{"custom":{"type":"http","url":"https://mcp.example.test","clientId":"client"}}}`
	if err := os.MkdirAll(filepath.Join(dir, ".beehive"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".beehive", "settings.json"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := NewCliWebHost(dir, t.TempDir()).mcpOAuthConfig("custom")
	if err != nil {
		t.Fatal(err)
	}
	if got.URL != "https://mcp.example.test" || got.ClientID == nil || *got.ClientID != "client" {
		t.Fatalf("config=%+v", got)
	}
}
