package daemon

// isScheduleCommand reports whether this command belongs to this routing stage.
func isScheduleCommand(commandType string) bool {
	switch commandType {
	case "agent_messages_status", "list_agent_peers", "cron_list", "heartbeats_list", "cron_cancel", "heartbeat_manage", "cron_add", "heartbeat_set", "agent_messages_pause", "agent_messages_resume":
		return true
	default:
		return false
	}
}

// ScheduleCommand identifies scheduling, heartbeat, and agent-message controls.
func ScheduleCommand(commandType string) bool {
	switch commandType {
	case "agent_messages_status", "list_agent_peers", "cron_list", "heartbeats_list", "cron_cancel", "heartbeat_manage", "cron_add", "heartbeat_set", "agent_messages_pause", "agent_messages_resume":
		return true
	default:
		return false
	}
}
