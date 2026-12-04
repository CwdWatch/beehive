package daemon

// isSavedSessionCommand reports whether this command belongs to this routing stage.
func isSavedSessionCommand(commandType string) bool {
	switch commandType {
	case "list", "list_saved_sessions", "search_session_content", "rename_saved_session":
		return true
	default:
		return false
	}
}

// SavedSessionCommand identifies saved-session operations handled by the supervisor.
func SavedSessionCommand(commandType string) bool {
	switch commandType {
	case "list", "list_saved_sessions", "search_session_content", "rename_saved_session", "delete_saved_session":
		return true
	default:
		return false
	}
}
