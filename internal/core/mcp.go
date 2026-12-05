package core

import (
	"bytes"
	"encoding/json"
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
	sort.SliceStable(entries, func(i, j int) bool { return strings.ToLower(entries[i].Label) < strings.ToLower(entries[j].Label) })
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

// SetBeginLogin wires or clears the interactive host-side login flow.
func (m *MCPManager) SetBeginLogin(beginLogin func(string) error) {
	m.beginLogin = beginLogin
}

// CanReleaseAcpServers reports whether ownerID may release the current ACP servers.
func (m *MCPManager) CanReleaseAcpServers(ownerID string) bool {
	m.acpMu.RLock()
	defer m.acpMu.RUnlock()
	return m.acpOwnerID == "" || m.acpOwnerID == ownerID
}

// ReplaceAcpServers replaces the ACP-supplied servers when ownerID owns the current set.
func (m *MCPManager) ReplaceAcpServers(servers []AcpMcpServerConfig, ownerID string) (bool, error) {
	if ownerID == "" {
		return false, fmt.Errorf("ACP MCP owner id is required")
	}
	m.acpMu.Lock()
	defer m.acpMu.Unlock()
	if len(servers) == 0 && m.acpOwnerID != ownerID {
		return false, nil
	}
	if len(servers) != 0 && m.acpOwnerID != "" && m.acpOwnerID != ownerID {
		return false, fmt.Errorf("ACP MCP configuration is owned by another client")
	}
	next := make(map[string]AcpMcpServerConfig, len(servers))
	for _, server := range servers {
		if _, exists := next[server.Name]; exists {
			return false, fmt.Errorf("Duplicate ACP MCP server: %s", server.Name)
		}
		next[server.Name] = cloneAcpMcpServerConfig(server)
	}
	unchanged := len(next) == len(m.acpServers)
	if unchanged {
		for name, config := range next {
			current, exists := m.acpServers[name]
			if !exists || !sameAcpMcpServerConfig(current, config) {
				unchanged = false
				break
			}
		}
	}
	if unchanged {
		return false, nil
	}
	m.acpServers = next
	m.acpOwnerID = ""
	if len(servers) != 0 {
		m.acpOwnerID = ownerID
	}
	return true, nil
}

func cloneAcpMcpServerConfig(config AcpMcpServerConfig) AcpMcpServerConfig {
	config.Args = append([]string(nil), config.Args...)
	if config.Env != nil {
		env := make(map[string]string, len(config.Env))
		for key, value := range config.Env {
			env[key] = value
		}
		config.Env = env
	}
	if config.Headers != nil {
		headers := make(map[string]string, len(config.Headers))
		for key, value := range config.Headers {
			headers[key] = value
		}
		config.Headers = headers
	}
	return config
}

func sameAcpMcpServerConfig(left, right AcpMcpServerConfig) bool {
	leftJSON, _ := json.Marshal(left)
	rightJSON, _ := json.Marshal(right)
	return bytes.Equal(leftJSON, rightJSON)
}

// GetDisabledBuiltinSkillOverrides returns skill exclusions for disconnected built-ins.
func (m *MCPManager) GetDisabledBuiltinSkillOverrides() []string {
	return m.disabledBuiltinSkillOverrides()
}

// GetEnabledPersistentGenericServers returns connected generic kernel servers.
func (m *MCPManager) GetEnabledPersistentGenericServers() []string {
	return m.enabledPersistentGenericServers()
}

// ConnectionRoster returns the sorted roster used by the MCP connections view.
func (m *MCPManager) ConnectionRoster() []McpConnectionEntry {
	generic := make(map[string]bool)
	for _, server := range m.enabledPersistentGenericServers() {
		generic[server] = true
	}
	integrations := make([]ResolvedIntegration, 0, len(m.integrations))
	for _, integration := range m.integrations {
		integrations = append(integrations, integration)
	}
	return McpConnectionRoster(integrations, generic, m.isAuthed)
}

// ListStatus returns the server rows used by the MCP list command.
func (m *MCPManager) ListStatus() []McpServerStatus {
	rows := make([]McpServerStatus, 0, len(m.integrations))
	for _, integration := range m.integrations {
		rows = append(rows, McpServerStatus{Server: integration.Server, Label: integration.Label, Enabled: m.isAuthed(integration), UsesOAuth: integration.UsesOAuth})
	}
	return rows
}
