package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
)

// TerminalMcpAuth runs MCP credential flows against the shared auth store.
type TerminalMcpAuth struct {
	CWD, AgentDir string
	HTTP          core.OAuthHttp
	PastePrompt   func(context.Context, string, bool, bool) (string, error)
	Progress      func(string)
	AuthURL       func(string, *string)
	OpenBrowser   func(string)
}

func NewTerminalMcpAuth(agentDir string) *TerminalMcpAuth {
	cwd, _ := os.Getwd()
	return &TerminalMcpAuth{CWD: cwd, AgentDir: agentDir, HTTP: core.NewReqwestOAuthHttp(), OpenBrowser: core.OpenInBrowser}
}

func (a *TerminalMcpAuth) userServers() map[string]core.McpServerConfig {
	var raw struct {
		Servers map[string]json.RawMessage `json:"mcpServers"`
	}
	_ = json.Unmarshal(core.CreateSettingsManager(a.CWD, a.AgentDir).GlobalRaw(), &raw)
	servers := make(map[string]core.McpServerConfig, len(raw.Servers))
	for name, data := range raw.Servers {
		if config, err := core.ParseMcpServerConfig(data); err == nil {
			servers[name] = config
		}
	}
	return servers
}

func (a *TerminalMcpAuth) manager() *core.MCPManager {
	var raw struct {
		CatalogSources []string `json:"mcpCatalogSources"`
	}
	_ = json.Unmarshal(core.CreateSettingsManager(a.CWD, a.AgentDir).GlobalRaw(), &raw)
	servers := a.userServers()
	return core.NewMCPManager(core.MCPManagerOptions{
		AuthStorage:       core.NewFileAuthStorage(a.AgentDir, core.NoOAuth{}),
		AgentDir:          a.AgentDir,
		GetUserServers:    func() map[string]core.McpServerConfig { return servers },
		GetCatalogSources: func() []string { return raw.CatalogSources },
	})
}

func (a *TerminalMcpAuth) oauthConfig(server string, manager *core.MCPManager) (core.McpOAuthConfig, error) {
	if user, ok := a.userServers()[server]; ok {
		if user.Type != "http" || user.OAuth == nil || !*user.OAuth {
			return core.McpOAuthConfig{}, fmt.Errorf("%s is not an OAuth MCP integration", server)
		}
		return core.McpOAuthConfig{Server: server, Label: server, URL: user.URL, ClientID: user.ClientID, ClientSecret: user.ClientSecret, CallbackPort: user.CallbackPort, Scopes: user.Scopes}, nil
	}
	desc := manager.ServiceDescriptor(server)
	if desc == nil {
		return core.McpOAuthConfig{}, fmt.Errorf("Unknown MCP integration: %s", server)
	}
	endpoint := desc.Transport.Endpoint()
	if endpoint == nil {
		return core.McpOAuthConfig{}, fmt.Errorf("%s is not an OAuth MCP integration", server)
	}
	if desc.AuthStrategy != core.AuthOauth && desc.AuthStrategy != core.AuthUnknown {
		return core.McpOAuthConfig{}, fmt.Errorf("%s does not use OAuth", server)
	}
	config := core.McpOAuthConfig{Server: server, Label: desc.Label, URL: *endpoint}
	if entry, ok := core.GetCatalogEntry(server); ok {
		config.Label, config.URL = entry.Label, entry.URL
	}
	if len(desc.ReviewedScopes) > 0 {
		scope := strings.Join(desc.ReviewedScopes, " ")
		config.Scopes = &scope
	}
	return config, nil
}

type terminalMcpLoginUI struct {
	auth *TerminalMcpAuth
	ctx  context.Context
}

func (u terminalMcpLoginUI) OnProgress(message string) {
	if u.auth.Progress != nil {
		u.auth.Progress(message)
	}
}
func (u terminalMcpLoginUI) OnAuth(url, instructions string) {
	text := instructions
	if u.auth.AuthURL != nil {
		u.auth.AuthURL(url, &text)
	}
	if u.auth.OpenBrowser != nil {
		u.auth.OpenBrowser(url)
	}
}
func (u terminalMcpLoginUI) OnPrompt(message, placeholder string) (string, error) {
	if u.auth.PastePrompt == nil {
		return "", errors.New("Login cancelled")
	}
	value, err := u.auth.PastePrompt(u.ctx, fmt.Sprintf("%s (e.g. %s)", message, placeholder), false, false)
	if err != nil {
		return "", err
	}
	if value == "" {
		return "", errors.New("Login cancelled")
	}
	return value, nil
}
func (u terminalMcpLoginUI) OnManualCodeInput() <-chan *string {
	if u.auth.PastePrompt == nil {
		return nil
	}
	ch := make(chan *string, 1)
	go func() {
		defer close(ch)
		value, err := u.auth.PastePrompt(u.ctx, "Paste the redirect URL below, or complete login in the browser:", false, true)
		if err == nil {
			ch <- &value
		}
	}()
	return ch
}

func (a *TerminalMcpAuth) Login(ctx context.Context, server string) (string, error) {
	manager := a.manager()
	config, err := a.oauthConfig(server, manager)
	if err != nil {
		return "", err
	}
	http := a.HTTP
	if http == nil {
		http = core.NewReqwestOAuthHttp()
	}
	credential, err := core.RunMcpOAuthLogin(ctx, http, config, terminalMcpLoginUI{a, ctx})
	if err != nil {
		return "", err
	}
	auth := core.NewFileAuthStorage(a.AgentDir, core.NoOAuth{})
	auth.Set("mcp:"+server, credential)
	if errs := auth.DrainErrors(); len(errs) > 0 {
		return "", fmt.Errorf("could not save the stored credential: %s", errs[0])
	}
	return fmt.Sprintf("Connected %s. Its skill activates in new sessions (/new).", server), nil
}

func (a *TerminalMcpAuth) PasteToken(ctx context.Context, server string) (string, error) {
	manager := a.manager()
	service := manager.ServiceDescriptor(server)
	if service == nil {
		return "", fmt.Errorf("%s is not a resolved MCP service.", server)
	}
	inputs, err := manager.PasteInstallInputs(server)
	if err != nil {
		return "", err
	}
	if a.PastePrompt == nil {
		return "", errors.New("Paste cancelled")
	}
	prompt := service.Label
	if len(service.Setup.Fields) > 0 {
		prompt = core.McpCredentialFieldPromptLabel(*service, service.Setup.Fields[0])
	}
	value, err := a.PastePrompt(ctx, fmt.Sprintf("Paste the %s for %s:", prompt, server), true, false)
	if err != nil || value == "" {
		return "", errors.New("Paste cancelled")
	}
	outcome, err := manager.InstallStaticToken(inputs.Server, value)
	if err != nil {
		return "", err
	}
	if outcome.Verified {
		return fmt.Sprintf("Connected %s.", server), nil
	}
	if outcome.Error != nil {
		return fmt.Sprintf("Saved the token for %s; verification pending (%s).", server, *outcome.Error), nil
	}
	return fmt.Sprintf("Saved the token for %s; verification pending.", server), nil
}

func (a *TerminalMcpAuth) APIKey(ctx context.Context, credential string) (string, error) {
	label := ""
	for _, row := range core.API_KEY_CREDENTIALS {
		if row[0] == credential {
			label = row[1]
			break
		}
	}
	if label == "" {
		return "", fmt.Errorf("%s is not a known api-key credential.", credential)
	}
	if a.PastePrompt == nil {
		return "", errors.New("Paste cancelled")
	}
	key, err := a.PastePrompt(ctx, fmt.Sprintf("Paste the API key for %s:", label), true, false)
	if err != nil || key == "" {
		return "", errors.New("Paste cancelled")
	}
	auth := core.NewFileAuthStorage(a.AgentDir, core.NoOAuth{})
	auth.Set(credential, core.AuthCredential{Type: "api_key", Key: key})
	if errs := auth.DrainErrors(); len(errs) > 0 {
		return "", fmt.Errorf("could not save the API key: %s", errs[0])
	}
	return fmt.Sprintf("Saved API key for %s. Its skill activates in new sessions (/new).", label), nil
}

func (a *TerminalMcpAuth) Logout(server string) (string, error) {
	provider := "mcp:" + server
	auth := core.NewFileAuthStorage(a.AgentDir, core.NoOAuth{})
	if _, ok := auth.GetAll().Credential(provider); !ok {
		return fmt.Sprintf("%s is not connected.", server), nil
	}
	auth.Logout(provider)
	if errs := auth.DrainErrors(); len(errs) > 0 {
		return "", fmt.Errorf("could not remove the stored credential: %s", errs[0])
	}
	return fmt.Sprintf("Disconnected %s. Its skill deactivates in new sessions (/new).", server), nil
}

// SetCredential stores a credential in the runtime's endpoint-bound MCP auth slot.
func (a *TerminalMcpAuth) SetCredential(server, credential string) error {
	var value core.AuthCredential
	if err := json.Unmarshal([]byte(credential), &value); err != nil {
		value = core.AuthCredential{Type: "oauth", Access: credential}
	}
	auth := core.NewFileAuthStorage(a.AgentDir, core.NoOAuth{})
	auth.Set("mcp:"+server, value)
	if errs := auth.DrainErrors(); len(errs) > 0 {
		return errors.New(errs[0])
	}
	return nil
}
