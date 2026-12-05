package core

// ReloadAuthStorage refreshes credentials from disk before rebuilding resolved MCP views.
func (m *MCPManager) ReloadAuthStorage() {
	m.authStorage.Reload()
	m.resolveIntegrationsOverCatalog()
}
