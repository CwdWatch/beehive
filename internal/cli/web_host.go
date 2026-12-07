package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/telemetry"
	"github.com/csmoke66/beehive/internal/types"
	"github.com/csmoke66/beehive/internal/web"
)

type CliWebHost struct {
	CWD, AgentDir          string
	telemetryClientFactory func(cwd, agentDir string) *telemetry.TelemetryClient
}

func NewCliWebHost(cwd, agentDir string) *CliWebHost {
	return &CliWebHost{CWD: cwd, AgentDir: agentDir, telemetryClientFactory: core.CliBridgeWebTelemetryClient}
}
func (h *CliWebHost) SettingsPath() string { return filepath.Join(h.AgentDir, "settings.json") }
func (h *CliWebHost) LoginURL(base, flow string) string {
	u, e := url.Parse(base)
	if e != nil {
		return base
	}
	q := u.Query()
	q.Set("flow", flow)
	u.RawQuery = q.Encode()
	return u.String()
}
func (h *CliWebHost) settings() *CliClientSettings { return NewCliClientSettings(h.CWD, h.AgentDir) }
func (h *CliWebHost) ProviderRows(_ context.Context, mode web.AuthMode) []web.ProviderRow {
	if mode == web.AuthLogout {
		return ProviderLogoutRows(h.AgentDir)
	}
	return ProviderLoginRows(h.AgentDir)
}
func (h *CliWebHost) RunFlow(ctx context.Context, req web.FlowRequest, ui web.FlowUI) web.FlowOutcome {
	outcome := h.runFlow(ctx, req, ui)
	h.trackWebCredentialFlow(req.Kind, outcome)
	return outcome
}

func (h *CliWebHost) runFlow(ctx context.Context, req web.FlowRequest, ui web.FlowUI) web.FlowOutcome {
	var result ProviderAuthResult
	switch req.Kind {
	case "providerKey":
		rows := ProviderLoginRows(h.AgentDir)
		var found *web.ProviderRow
		for i := range rows {
			if rows[i].ID == req.Provider {
				found = &rows[i]
				break
			}
		}
		if found == nil {
			return web.FlowOutcome{Kind: "error", Message: "Unknown provider " + req.Provider + "."}
		}
		result = ProviderKeyLogin(h.AgentDir, *found, req.Key)
	case "providerLogout":
		rows := ProviderLogoutRows(h.AgentDir)
		for _, row := range rows {
			if row.ID == req.Provider {
				result = ProviderLogout(h.AgentDir, row)
				return providerWebOutcome(result)
			}
		}
		return web.FlowOutcome{Kind: "error", Message: "Unknown provider " + req.Provider + "."}
	case "mcpKey":
		value, err := ui.Prompt(ctx, "Enter API key", web.PromptInput{Masked: true})
		if err != nil {
			return web.FlowOutcome{Kind: "error", Message: err.Error()}
		}
		if value == nil || *value == "" {
			return web.FlowOutcome{Kind: "cancelled"}
		}
		if err := ProviderKeyLogin(h.AgentDir, web.ProviderRow{ID: req.Credential, Name: req.Credential, AuthType: web.AuthApiKey}, *value); err.Kind == "error" {
			return web.FlowOutcome{Kind: "error", Message: err.Message}
		}
		return web.FlowOutcome{Kind: "status", Message: "Saved API key."}
	case "mcpLogout":
		message, err := NewTerminalMcpAuth(h.AgentDir).Logout(req.Server)
		if err != nil && !os.IsNotExist(err) {
			return web.FlowOutcome{Kind: "error", Message: err.Error()}
		}
		if err := core.CliBridgeMcpOAuthLogout(h.AgentDir, req.Server); err != nil {
			return web.FlowOutcome{Kind: "error", Message: err.Error()}
		}
		return web.FlowOutcome{Kind: "status", Message: message}
	case "providerLogin":
		var row *web.ProviderRow
		for _, candidate := range ProviderLoginRows(h.AgentDir) {
			if candidate.ID == req.Provider {
				row = &candidate
				break
			}
		}
		if row == nil {
			return web.FlowOutcome{Kind: "error", Message: "Unknown provider " + req.Provider + "."}
		}
		if row.AuthType != web.AuthOauth {
			return web.FlowOutcome{Kind: "error", Message: "Provider requires an API key."}
		}
		panel := &PanelSubscriptionLoginUI{
			Cancelled: ui.Cancelled,
			AuthURL:   func(u string, instructions *string) { ui.AuthURL(u, instructions) },
			Progress:  ui.Progress,
			Waiting:   ui.Waiting,
			PastePrompt: func(c context.Context, prompt string, allowEmpty, masked bool) (string, error) {
				value, err := ui.Prompt(c, prompt, web.PromptInput{Masked: masked, AllowEmpty: allowEmpty})
				if err != nil {
					return "", err
				}
				if value == nil {
					return "", context.Canceled
				}
				return *value, nil
			},
			ProviderID: req.Provider,
			Context:    ctx,
		}
		codexUI := &PanelCodexLoginUI{
			Cancelled: panel.Cancelled,
			AuthURL: func(u, instructions string) {
				var value *string
				if instructions != "" {
					value = &instructions
				}
				panel.OnAuth(u, value)
			},
			Paste: func(c context.Context, prompt string) (string, error) {
				value, err := ui.Prompt(c, prompt, web.PromptInput{Masked: true})
				if err != nil {
					return "", err
				}
				if value == nil {
					return "", context.Canceled
				}
				return *value, nil
			},
		}
		result = RunWebProviderLogin(ctx, h.AgentDir, row.Name, req.Provider, panel, codexUI)
	case "mcpPaste":
		auth := NewTerminalMcpAuth(h.AgentDir)
		auth.CWD = h.CWD
		var promptErr error
		cancelled := false
		auth.PastePrompt = func(ctx context.Context, prompt string, masked, allowEmpty bool) (string, error) {
			value, err := ui.Prompt(ctx, prompt, web.PromptInput{Masked: masked, AllowEmpty: allowEmpty})
			promptErr = err
			if value == nil || *value == "" {
				cancelled = true
				return "", err
			}
			return *value, err
		}
		message, err := auth.PasteToken(ctx, req.Server)
		if promptErr != nil {
			return web.FlowOutcome{Kind: "error", Message: promptErr.Error()}
		}
		if cancelled {
			return web.FlowOutcome{Kind: "cancelled"}
		}
		if err != nil {
			return web.FlowOutcome{Kind: "error", Message: err.Error()}
		}
		return web.FlowOutcome{Kind: "status", Message: message}
	case "mcpLogin":
		cfg, err := h.mcpOAuthConfig(req.Server)
		if err != nil {
			return web.FlowOutcome{Kind: "error", Message: err.Error()}
		}
		adapter := cliMcpLoginUI{ctx: ctx, ui: ui}
		if err := core.CliBridgeMcpOAuthLogin(ctx, h.AgentDir, cfg, adapter); err != nil {
			return web.FlowOutcome{Kind: "error", Message: err.Error()}
		}
		return web.FlowOutcome{Kind: "status", Message: "Logged in to " + req.Server + "."}
	default:
		return web.FlowOutcome{Kind: "error", Message: "Unknown flow request."}
	}
	return providerWebOutcome(result)
}
func webFlowTelemetryName(kind string) string {
	switch kind {
	case "providerKey":
		return "provider_key"
	case "providerLogin":
		return "provider_login"
	case "providerLogout":
		return "provider_logout"
	case "mcpLogin":
		return "mcp_login"
	case "mcpPaste":
		return "mcp_paste"
	case "mcpKey":
		return "mcp_key"
	case "mcpLogout":
		return "mcp_logout"
	default:
		return ""
	}
}

func (h *CliWebHost) trackWebCredentialFlow(kind string, outcome web.FlowOutcome) {
	flow := webFlowTelemetryName(kind)
	outcomeName := outcome.Kind
	if flow == "" {
		return
	}
	switch outcomeName {
	case "status", "error", "cancelled":
	default:
		return
	}
	cwd, agentDir := h.CWD, h.AgentDir
	factory := h.telemetryClientFactory
	if factory == nil {
		factory = core.CliBridgeWebTelemetryClient
	}
	go func() {
		if !core.CliBridgeTelemetryEnabled(cwd, agentDir) {
			return
		}
		client := factory(cwd, agentDir)
		telemetry.WebCredentialFlowFinished{Flow: flow, Outcome: outcomeName}.Track(client)
		_ = client.Shutdown(context.Background())
	}()
}

func providerWebOutcome(r ProviderAuthResult) web.FlowOutcome {
	return web.FlowOutcome{Kind: r.Kind, Message: r.Message}
}
func (h *CliWebHost) HarnessEntries(session string) ([]json.RawMessage, error) {
	var sf *string
	if session != "" {
		sf = &session
	}
	rows, err := h.settings().HarnessEntries(sf)
	if err != nil {
		return nil, err
	}
	out := make([]json.RawMessage, 0, len(rows))
	for _, row := range rows {
		b, e := json.Marshal(row)
		if e != nil {
			return nil, e
		}
		out = append(out, b)
	}
	return out, nil
}
func (h *CliWebHost) DeleteHarnessEntry(session string, raw json.RawMessage) error {
	var entry map[string]any
	if err := json.Unmarshal(raw, &entry); err != nil {
		return err
	}
	var sf *string
	if session != "" {
		sf = &session
	}
	return h.settings().DeleteHarnessEntry(sf, entry)
}
func (h *CliWebHost) ChildPolicy(session string) (json.RawMessage, error) {
	c, e := h.settings().ChildModelChoices(session)
	if e != nil {
		return nil, e
	}
	inherited := any("all")
	if c.Policy.Inherited.Kind == "patterns" {
		inherited = c.Policy.Inherited.PatternCount
	}
	if c.Policy.Inherited.Kind == "unreadable" {
		inherited = "unreadable"
	}
	models := make([]map[string]any, 0, len(c.Models))
	for _, m := range c.Models {
		models = append(models, map[string]any{"selector": m.Selector, "name": m.Name, "allowed": m.Allowed, "inherited": m.Inherited})
	}
	effort := any(nil)
	if c.Policy.Effort != nil {
		effort = c.Policy.Effort.WireName()
	}
	return json.Marshal(map[string]any{"modelRules": c.Policy.ModelRules, "inherited": inherited, "effort": effort, "models": models})
}
func (h *CliWebHost) SetChildPolicy(session string, models web.FieldUpdate[[]string], effort web.FieldUpdate[string]) error {
	s := h.settings()
	if models.Set {
		if err := s.SetChildModels(session, models.Value); err != nil {
			return err
		}
	} else if models.Clear {
		if err := s.SetChildModels(session, nil); err != nil {
			return err
		}
	}
	var level *types.ModelThinkingLevel
	if effort.Set {
		var v types.ModelThinkingLevel
		if err := json.Unmarshal([]byte(fmt.Sprintf("%q", effort.Value)), &v); err != nil {
			return fmt.Errorf("Invalid effort: %w", err)
		}
		level = &v
	}
	if effort.Set || effort.Clear {
		return s.SetChildEffort(session, level)
	}
	return nil
}
func (h *CliWebHost) GlobalModels() (json.RawMessage, error) {
	c, e := h.settings().GlobalModelChoices()
	if e != nil {
		return nil, e
	}
	rows := make([]map[string]any, 0, len(c.Models))
	for _, m := range c.Models {
		rows = append(rows, map[string]any{"selector": m.Selector, "name": m.Name, "allowed": m.Allowed})
	}
	return json.Marshal(map[string]any{"unrestricted": c.Unrestricted, "models": rows})
}
func (h *CliWebHost) SetGlobalModels(models []string) error {
	return h.settings().SetGlobalModels(models)
}
func (h *CliWebHost) ShareGist(ctx context.Context, file *os.File) (web.ShareLinks, error) {
	switch probeGhAuth(ctx) {
	case ghAuthOK:
		return gistOutcome(ctx, file.Name())
	case ghAuthNotLoggedIn:
		return web.ShareLinks{}, fmt.Errorf("GitHub CLI is not logged in. Run 'gh auth login' first.")
	case ghAuthNotInstalled:
		return web.ShareLinks{}, fmt.Errorf("GitHub CLI (gh) is not installed. Install it from https://cli.github.com/")
	}
	return web.ShareLinks{}, fmt.Errorf("unknown GitHub CLI authentication status")
}

type cliMcpLoginUI struct {
	ctx context.Context
	ui  web.FlowUI
}

func (u cliMcpLoginUI) OnProgress(message string)        { u.ui.Progress(message) }
func (u cliMcpLoginUI) OnAuth(link, instructions string) { u.ui.AuthURL(link, &instructions) }
func (u cliMcpLoginUI) OnPrompt(message, placeholder string) (string, error) {
	v, e := u.ui.Prompt(u.ctx, message, web.PromptInput{Masked: true})
	if e != nil {
		return "", e
	}
	if v == nil {
		return "", context.Canceled
	}
	return *v, nil
}
func (u cliMcpLoginUI) OnManualCodeInput() <-chan *string {
	ch := make(chan *string, 1)
	go func() {
		defer close(ch)
		v, e := u.ui.Prompt(u.ctx, "Paste redirect URL or authorization code", web.PromptInput{AllowEmpty: true})
		if e == nil {
			ch <- v
		} else {
			ch <- nil
		}
	}()
	return ch
}
func (h *CliWebHost) mcpOAuthConfig(server string) (core.McpOAuthConfig, error) {
	cfg := core.McpServerConfig{}
	path := filepath.Join(h.AgentDir, "settings.json")
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return core.McpOAuthConfig{}, err
	}
	if err == nil {
		var doc struct {
			McpServers map[string]core.McpServerConfig `json:"mcpServers"`
		}
		if err = json.Unmarshal(data, &doc); err != nil {
			return core.McpOAuthConfig{}, fmt.Errorf("invalid MCP settings %s: %w", path, err)
		}
		cfg = doc.McpServers[server]
	}
	label := server
	if cfg.URL == "" {
		entry, ok := core.GetCatalogEntry(server)
		if !ok {
			return core.McpOAuthConfig{}, fmt.Errorf("Unknown MCP server %s", server)
		}
		cfg.URL = entry.URL
		label = entry.Label
	}
	return core.McpOAuthConfig{Server: server, Label: label, URL: cfg.URL, ClientID: cfg.ClientID, CallbackPort: cfg.CallbackPort, ClientSecret: cfg.ClientSecret, Scopes: cfg.Scopes}, nil
}

var _ web.WebHost = (*CliWebHost)(nil)
