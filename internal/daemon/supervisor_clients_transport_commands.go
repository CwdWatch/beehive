package daemon

// TransportCommand identifies worker transport and persistent-shell operations.
func TransportCommand(commandType string) bool {
	switch commandType {
	case "get_direct_worker_transport", "get_worker_peer_transport", "list_persistent_shells", "get_provider_status", "tail_persistent_shell", "kill_persistent_shell":
		return true
	default:
		return false
	}
}
