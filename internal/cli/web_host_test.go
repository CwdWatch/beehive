package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/web"
)

type noPromptFlowUI struct {
	web.FlowUI
	t *testing.T
}

func (ui noPromptFlowUI) Prompt(context.Context, string, web.PromptInput) (*string, error) {
	ui.t.Error("unknown service must not prompt")
	return nil, nil
}

func TestWebMcpPasteRejectsUnknownServiceBeforePrompt(t *testing.T) {
	cwd, agentDir := t.TempDir(), t.TempDir()
	got := NewCliWebHost(cwd, agentDir).runFlow(context.Background(), web.FlowRequest{Kind: "mcpPaste", Server: "no-such-service"}, noPromptFlowUI{t: t})
	want := web.FlowOutcome{Kind: "error", Message: "no-such-service is not a resolved MCP service."}
	if got != want {
		t.Fatalf("got %#v, want %#v", got, want)
	}
	if _, ok := core.NewFileAuthStorage(agentDir, core.NoOAuth{}).GetAll().Credential("mcp:no-such-service"); ok {
		t.Fatal("unexpected credential for unknown service")
	}
}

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
