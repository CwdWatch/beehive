package core

import (
	"fmt"
	"os"
	"sort"
	"strings"
)

// ResolvedIntegration is a catalog/user entry together with its authentication state.
type ResolvedIntegration struct {
	Server                 string
	Label                  string
	Config                 McpServerConfig
	UsesOAuth              bool
	UserDeclared           bool
	CatalogServiceID       *string
	StaticTokenEligible    bool
	CredentialFreeEligible bool
	BlockedReason          *string
}

// McpServerStatus is one /mcp list row.
type McpServerStatus struct {
	Server    string `json:"server"`
	Label     string `json:"label"`
	Enabled   bool   `json:"enabled"`
	UsesOAuth bool   `json:"usesOAuth"`
}

// McpConnectionEntry is one row in the MCP connections view.
type McpConnectionEntry struct {
	Server       string `json:"server"`
	Label        string `json:"label"`
	Connected    bool   `json:"connected"`
	UsesOAuth    bool   `json:"usesOAuth"`
	AuthKind     string `json:"authKind"`
	Transport    string `json:"transport"`
	UserDeclared bool   `json:"userDeclared"`
	Generic      bool   `json:"generic"`
}

func McpProviderID(server string) string { return "mcp:" + server }

func IsGenericServerName(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	for i, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || i > 0 && (r == '_' || r == '-')) {
			return false
		}
	}
	return true
}

// McpConnectionRoster sorts rows by case-folded label.
func McpConnectionRoster(integrations []ResolvedIntegration, enabledGeneric map[string]bool, isAuthed func(ResolvedIntegration) bool) []McpConnectionEntry {
	entries := make([]McpConnectionEntry, 0, len(integrations))
	for _, integration := range integrations {
		transport := integration.Config.ServerType()
		authKind := transport
		if integration.UsesOAuth {
			authKind = "subscription"
		} else if integration.Config.BearerTokenEnvVar != nil {
			authKind = "api key"
		}
		entries = append(entries, McpConnectionEntry{Server: integration.Server, Label: integration.Label, Connected: isAuthed(integration), UsesOAuth: integration.UsesOAuth, AuthKind: authKind, Transport: transport, UserDeclared: integration.UserDeclared, Generic: enabledGeneric[integration.Server]})
	}
	sort.Slice(entries, func(i, j int) bool { return strings.ToLower(entries[i].Label) < strings.ToLower(entries[j].Label) })
	return entries
}

// McpBuiltinSkillOverrides returns skill exclusions for disconnected built-ins.
func McpBuiltinSkillOverrides(integrations map[string]ResolvedIntegration, isAuthed func(ResolvedIntegration) bool) []string {
	var result []string
	for _, row := range BuiltinMcpCatalog {
		integration, ok := integrations[row[0]]
		if ok && !isAuthed(integration) {
			result = append(result, fmt.Sprintf("-%s/SKILL.md", row[0]))
		}
	}
	return result
}

// MCPManagerPromptGating constructs the manager used by prompt and generic-resource authorization.
func MCPManagerPromptGating(userServers map[string]McpServerConfig, agentDir string) ([]string, []string, *MCPManager) {
	servers := make(map[string]McpServerConfig, len(userServers))
	for name, config := range userServers {
		servers[name] = config
	}
	getServers := func() map[string]McpServerConfig {
		copy := make(map[string]McpServerConfig, len(servers))
		for name, config := range servers {
			copy[name] = config
		}
		return copy
	}
	manager := NewMCPManager(MCPManagerOptions{
		AuthStorage:    NewFileAuthStorage(agentDir, NewMcpOAuth(getServers)),
		GetUserServers: getServers,
		AgentDir:       agentDir,
	})
	return manager.disabledBuiltinSkillOverrides(), manager.enabledPersistentGenericServers(), manager
}

func (m *MCPManager) disabledBuiltinSkillOverrides() []string {
	return McpBuiltinSkillOverrides(m.integrations, m.isAuthed)
}

func (m *MCPManager) enabledPersistentGenericServers() []string {
	servers := make([]string, 0)
	for _, integration := range m.integrations {
		if !IsGenericServerName(integration.Server) {
			continue
		}
		if integration.UserDeclared {
			if _, builtin := GetCatalogEntry(integration.Server); builtin {
				continue
			}
		} else {
			service := m.ServiceDescriptor(integration.Server)
			if integration.CatalogServiceID == nil || service == nil || service.LegacyBuiltin {
				continue
			}
		}
		if m.isAuthed(integration) {
			servers = append(servers, integration.Server)
		}
	}
	sort.Strings(servers)
	return servers
}

func (m *MCPManager) isAuthed(integration ResolvedIntegration) bool {
	if integration.BlockedReason != nil || !integration.Config.IsEnabled() {
		return false
	}
	if integration.UserDeclared && m.IsReservedServerName(integration.Server) {
		return false
	}
	if integration.Config.Type == "stdio" {
		return true
	}
	if integration.Config.Type != "http" {
		return false
	}
	all := m.authStorage.GetAll()
	credential, hasCredential := all.Credential(McpProviderID(integration.Server))
	var credentialPtr *AuthCredential
	if hasCredential {
		credentialPtr = &credential
	}
	if !integration.UserDeclared && !integration.UsesOAuth {
		if integration.CredentialFreeEligible {
			return true
		}
		return integration.StaticTokenEligible && mcpStaticTokenUsable(credentialPtr, integration.Config.URL) == nil
	}
	if integration.Config.BearerTokenEnvVar != nil {
		value, ok := os.LookupEnv(*integration.Config.BearerTokenEnvVar)
		return ok && strings.TrimSpace(value) != ""
	}
	return oauthGrantUsable(credentialPtr, integration.Config.URL) == nil
}
