package daemon

// Platform endpoint helpers expose the shared platform naming contract.
func DaemonSocketDir() string  { return SocketDir() }
func DaemonSocketPath() string { return DefaultDaemonSocketPath() }
