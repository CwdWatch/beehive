package daemon

// isAttachCommand reports whether this command belongs to this routing stage.
func isAttachCommand(commandType string) bool {
	switch commandType {
	case "acquire_session_input_pause", "release_session_input_pause", "detach", "reattach":
		return true
	default:
		return false
	}
}

// AttachEventName selects the lifecycle event for a client attach-family command.
func AttachEventName(commandType string) string {
	if commandType == "reattach" {
		return "reattach"
	}
	return "attach"
}

// DetachShouldSucceed reports whether an unknown selector is the special detach
// case that succeeds without detaching any session.
func DetachShouldSucceed(commandType, errorCode string) bool {
	return commandType == "detach" && errorCode == "unknown_active_session"
}
