package core

import "errors"

// ReloadAuthStorage refreshes credentials from disk before rebuilding resolved MCP views.
func (m *MCPManager) ReloadAuthStorage() error {
	m.authStorage.Reload()
	if loadError := m.authStorage.LoadError(); loadError != nil {
		return errors.New(*loadError)
	}
	m.resolveIntegrationsOverCatalog()
	return nil
}
