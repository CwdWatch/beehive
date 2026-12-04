package daemon

// SavedSessionCommand identifies saved-session operations handled by the supervisor.
func SavedSessionCommand(commandType string) bool {
	switch commandType {
	case "list", "list_saved_sessions", "search_session_content", "rename_saved_session", "delete_saved_session":
		return true
	default:
		return false
	}
}
