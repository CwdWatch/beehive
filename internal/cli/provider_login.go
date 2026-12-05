package cli

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/web"
)

var subscriptionProviders = [][2]string{{"anthropic", "Anthropic (Claude Pro/Max)"}, {"github-copilot", "GitHub Copilot"}, {"openai-codex", "ChatGPT Plus/Pro (Codex Subscription)"}, {"xai", "xAI (Grok)"}}
var builtInProviderDisplayNames = [][2]string{{"anthropic", "Anthropic"}, {"amazon-bedrock", "Amazon Bedrock"}, {"azure-openai-responses", "Azure OpenAI Responses"}, {"cerebras", "Cerebras"}, {"cloudflare-ai-gateway", "Cloudflare AI Gateway"}, {"cloudflare-workers-ai", "Cloudflare Workers AI"}, {"deepseek", "DeepSeek"}, {"fireworks", "Fireworks"}, {"google", "Google Gemini"}, {"google-vertex", "Google Vertex AI"}, {"groq", "Groq"}, {"huggingface", "Hugging Face"}, {"kimi-coding", "Kimi For Coding"}, {"mistral", "Mistral"}, {"minimax", "MiniMax"}, {"minimax-cn", "MiniMax (China)"}, {"moonshotai", "Moonshot AI"}, {"moonshotai-cn", "Moonshot AI (China)"}, {"opencode", "OpenCode Zen"}, {"opencode-go", "OpenCode Go"}, {"openai", "OpenAI"}, {"openrouter", "OpenRouter"}, {"orcarouter", "OrcaRouter"}, {"vercel-ai-gateway", "Vercel AI Gateway"}, {"xai", "xAI (Grok)"}, {"zai", "ZAI"}, {"xiaomi", "Xiaomi MiMo"}, {"xiaomi-token-plan-cn", "Xiaomi MiMo Token Plan (China)"}, {"xiaomi-token-plan-ams", "Xiaomi MiMo Token Plan (Amsterdam)"}, {"xiaomi-token-plan-sgp", "Xiaomi MiMo Token Plan (Singapore)"}}

const anthropicSubscriptionAuthWarning = "Anthropic subscription auth is active. Usage draws from your plan limits, but Beehive identifies as Claude Code and this may violate Anthropic's terms — your account can be restricted or banned. An Anthropic API key avoids the risk. Manage usage at https://claude.ai/settings/usage."

func providerDisplayName(id string) string {
	for _, row := range builtInProviderDisplayNames {
		if row[0] == id {
			return row[1]
		}
	}
	return id
}
func isAPIKeyLoginProvider(id string, builtins map[string]bool) bool {
	for _, row := range builtInProviderDisplayNames {
		if row[0] == id {
			return true
		}
	}
	return !builtins[id]
}
func providerStatus(credential *core.AuthCredential, status core.AuthStatus, authType web.AuthType) *string {
	label := ""
	if status.Source != nil && *status.Source == core.AuthSourceStale {
		label = "expired"
		if status.Label != nil {
			label = *status.Label
		}
		return &label
	}
	if status.Source != nil && *status.Source != core.AuthSourceStored {
		if authType == web.AuthApiKey {
			switch *status.Source {
			case core.AuthSourceEnvironment:
				label = "env: API key"
				if status.Label != nil {
					label = "env: " + *status.Label
				}
			case core.AuthSourceRuntime:
				label = "runtime API key"
			case core.AuthSourceFallback:
				label = "custom API key"
			case core.AuthSourceModelsJsonKey:
				label = "key in models.json"
			case core.AuthSourceModelsJsonCommand:
				label = "command in models.json"
			default:
				label = "unconfigured"
			}
			return &label
		}
		label = "unconfigured"
		return &label
	}
	if credential != nil {
		typ := web.AuthApiKey
		if credential.Type == "oauth" {
			typ = web.AuthOauth
		}
		if typ == authType {
			label = "configured"
		} else if typ == web.AuthOauth {
			label = "subscription configured"
		} else {
			label = "API key configured"
		}
		return &label
	}
	if authType != web.AuthApiKey {
		label = "unconfigured"
		return &label
	}
	return nil
}
func ProviderLoginRows(agentDir string) []web.ProviderRow {
	auth := core.NewFileAuthStorage(agentDir, core.NoOAuth{})
	rows := make([]web.ProviderRow, 0)
	for _, p := range subscriptionProviders {
		c, ok := auth.GetAll().Credential(p[0])
		var cp *core.AuthCredential
		if ok {
			cp = &c
		}
		status := auth.GetAuthStatus(p[0])
		rows = append(rows, web.ProviderRow{ID: p[0], Name: p[1], AuthType: web.AuthOauth, Status: providerStatus(cp, status, web.AuthOauth), Configured: status.Configured, Available: true})
	}
	registry := core.NewFileModelRegistry(auth, filepath.Join(agentDir, "models.json"))
	builtins := map[string]bool{}
	for _, id := range ai.GetProviders() {
		builtins[id] = true
	}
	ids := []string{}
	seen := map[string]bool{}
	for _, m := range registry.GetAll() {
		if !seen[m.Provider] {
			seen[m.Provider] = true
			ids = append(ids, m.Provider)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		if !isAPIKeyLoginProvider(id, builtins) {
			continue
		}
		c, ok := auth.GetAll().Credential(id)
		var cp *core.AuthCredential
		if ok {
			cp = &c
		}
		status := auth.GetAuthStatus(id)
		rows = append(rows, web.ProviderRow{ID: id, Name: providerDisplayName(id), AuthType: web.AuthApiKey, Status: providerStatus(cp, status, web.AuthApiKey), Configured: status.Configured, Available: true})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		ac := a.Status != nil && *a.Status == "configured"
		bc := b.Status != nil && *b.Status == "configured"
		if ac != bc {
			return ac
		}
		if a.AuthType != b.AuthType {
			return a.AuthType == web.AuthOauth
		}
		return a.Name < b.Name
	})
	return rows
}
func ProviderLogoutRows(agentDir string) []web.ProviderRow {
	auth := core.NewFileAuthStorage(agentDir, core.NoOAuth{})
	rows := []web.ProviderRow{}
	for _, id := range auth.List() {
		c, ok := auth.GetAll().Credential(id)
		if !ok {
			continue
		}
		typ := web.AuthApiKey
		if c.Type == "oauth" {
			typ = web.AuthOauth
		}
		name := providerDisplayName(id)
		if strings.HasPrefix(id, "mcp:") {
			name = strings.TrimPrefix(id, "mcp:")
		}
		for _, v := range core.API_KEY_CREDENTIALS {
			if v[0] == id {
				name = v[1]
			}
		}
		label := "configured"
		rows = append(rows, web.ProviderRow{ID: id, Name: name, AuthType: typ, Status: &label, Configured: true, Available: true})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	return rows
}
func ProviderKeyLogin(agentDir string, row web.ProviderRow, key string) ProviderAuthResult {
	if row.AuthType == web.AuthOauth {
		return ProviderAuthResult{Kind: "cancelled"}
	}
	if key == "" {
		return ProviderAuthResult{Kind: "error", Message: fmt.Sprintf("Failed to save API key for %s: API key cannot be empty.", row.Name)}
	}
	auth := core.NewFileAuthStorage(agentDir, core.NoOAuth{})
	auth.Set(row.ID, core.AuthCredential{Type: "api_key", Key: key})
	if errs := auth.DrainErrors(); len(errs) > 0 {
		return ProviderAuthResult{Kind: "error", Message: "could not save the API key: " + errs[0]}
	}
	return ProviderAuthResult{Kind: "status", Message: fmt.Sprintf("Saved API key for %s. Credentials saved to %s", row.Name, filepath.Join(agentDir, "auth.json"))}
}
func ProviderLogout(agentDir string, row web.ProviderRow) ProviderAuthResult {
	auth := core.NewFileAuthStorage(agentDir, core.NoOAuth{})
	if !auth.Has(row.ID) {
		return ProviderAuthResult{Kind: "status", Message: row.Name + " is not configured."}
	}
	auth.Logout(row.ID)
	if errs := auth.DrainErrors(); len(errs) > 0 {
		return ProviderAuthResult{Kind: "error", Message: "Logout failed: " + errs[0]}
	}
	if row.AuthType == web.AuthOauth {
		return ProviderAuthResult{Kind: "status", Message: "Logged out of " + row.Name}
	}
	return ProviderAuthResult{Kind: "status", Message: fmt.Sprintf("Removed stored API key for %s. Environment variables and models.json config are unchanged.", row.Name)}
}
func AnthropicSubscriptionWarning(agentDir string) *string {
	auth := core.NewFileAuthStorage(agentDir, core.NoOAuth{})
	if c, ok := auth.GetAll().Credential("anthropic"); ok && c.Type == "oauth" {
		return stringPtr(anthropicSubscriptionAuthWarning)
	}
	if key := auth.GetAPIKey("anthropic"); key != nil && strings.HasPrefix(*key, "sk-ant-oat") {
		return stringPtr(anthropicSubscriptionAuthWarning)
	}
	return nil
}
func stringPtr(s string) *string { return &s }
