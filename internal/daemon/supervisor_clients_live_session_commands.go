package daemon

// isLiveSessionCommand reports whether this command belongs to this routing stage.
func isLiveSessionCommand(commandType string) bool {
	switch commandType {
	case "create", "send_message", "prompt", "prompt_and_wait", "cancel_prompt_admission", "complete_owned_session", "promote_owned_session", "retry_worker", "abort_compaction":
		return true
	default:
		return false
	}
}

// LiveSessionCommand reports whether a command is routed through the live-session handler.
func LiveSessionCommand(commandType string) bool {
	switch commandType {
	case "create", "send_message", "prompt", "prompt_and_wait", "cancel_prompt_admission", "complete_owned_session", "promote_owned_session", "retry_worker", "abort_compaction":
		return true
	default:
		return false
	}
}
