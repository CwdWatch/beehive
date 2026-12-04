package daemon

// SupervisorOptions configures the daemon socket and agent data directory.
type SupervisorOptions struct {
	SocketPath string
	AgentDir   string
}
