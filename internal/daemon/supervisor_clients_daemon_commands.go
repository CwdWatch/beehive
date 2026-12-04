package daemon

import "strings"

// isDaemonCommand reports whether this command belongs to this routing stage.
func isDaemonCommand(commandType string) bool {
	switch commandType {
	case "ack_result", "restart", "shutdown", "roster_subscribe", "roster_unsubscribe", "worker_idle_passivation", "worker_roster_delta", "worker_register":
		return true
	default:
		return false
	}
}

// ShutdownLogFields sanitizes request-controlled IDs before writing attribution to logs.
func ShutdownLogFields(clientID, commandID string) (string, string) {
	clean := func(value string) string { return strings.NewReplacer("\n", " ", "\r", " ").Replace(value) }
	return clean(clientID), clean(commandID)
}

// DaemonCommandHandledLocally identifies commands consumed by the supervisor rather
// than forwarded to a session worker.
func DaemonCommandHandledLocally(commandType string) bool {
	switch commandType {
	case "ack_result", "shutdown", "restart", "roster_subscribe", "roster_unsubscribe",
		"worker_register", "worker_event", "worker_request", "worker_response":
		return true
	default:
		return false
	}
}
