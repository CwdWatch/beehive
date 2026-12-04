package daemon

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
