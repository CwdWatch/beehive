package cli

import (
	"fmt"
	"os"
)

// StopDiscoveredDaemon stops an unreachable service by PID; reachable services
// are left to the daemon protocol rather than killed behind their clients.
func StopDiscoveredDaemon(d DaemonInfo, force bool) error {
	if d.Status == DaemonOrphanFile {
		return os.Remove(d.SocketPath)
	}
	if d.Status != DaemonUnreachable || !force || d.PID == nil {
		return fmt.Errorf("daemon is not a safe force-stop target")
	}
	return KillDaemon(*d.PID)
}
