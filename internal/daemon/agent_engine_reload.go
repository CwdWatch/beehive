package daemon

import "fmt"

// LiveInputReloader refreshes credentials and server settings for a running session.
type LiveInputReloader interface {
	ReloadAuthStorage() error
	Refresh()
}

// ReloadLiveInputs applies external MCP/auth changes. Refresh always runs, while
// an auth reload error is returned so callers cannot report false success.
func ReloadLiveInputs(manager LiveInputReloader) error {
	err := manager.ReloadAuthStorage()
	manager.Refresh()
	return err
}

func (e *AgentSessionEngine) ReloadAuthStorage() error {
	if manager := e.ACPMCPManager(); manager != nil {
		return manager.ReloadAuthStorage()
	}
	auth := e.requestAuthStore()
	auth.Reload()
	if message := auth.LoadError(); message != nil {
		return fmt.Errorf("reload auth storage: %s", *message)
	}
	return nil
}

func (e *AgentSessionEngine) Refresh() {
	if manager := e.ACPMCPManager(); manager != nil {
		manager.RefreshCatalog()
	}
	e.modelRegistryMu.RLock()
	registry := e.modelRegistry
	e.modelRegistryMu.RUnlock()
	if registry != nil {
		registry.Refresh()
	}
}
