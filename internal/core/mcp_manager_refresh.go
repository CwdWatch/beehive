package core

import "errors"

// ReloadAuthStorage refreshes credentials from disk before rebuilding resolved MCP views.
func (m *MCPManager) ReloadAuthStorage() error {
	m.authStorage.Reload()
	m.resolveIntegrationsOverCatalog()
	if loadError := m.authStorage.LoadError(); loadError != nil {
		return errors.New(*loadError)
	}
	return nil
}
