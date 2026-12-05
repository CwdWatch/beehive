package cli

import (
	"fmt"
	"os"
	"strings"
)

func RunShutdown(args []string) int {
	force := false
	jsonMode := false
	for _, a := range args {
		switch a {
		case "--force":
			force = true
		case "--json":
			jsonMode = true
		default:
			fmt.Fprintln(os.Stderr, "Unknown shutdown option:", a)
			return 2
		}
	}
	var stopped, failed []string
	for _, d := range ScanListeningDaemons(AppName) {
		if d.PID == uint32(os.Getpid()) {
			continue
		}
		if !force {
			failed = append(failed, fmt.Sprintf("%s: use --force to stop", d.SocketPath))
			continue
		}
		if e := KillDaemon(int(d.PID)); e != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", d.SocketPath, e))
		} else {
			stopped = append(stopped, d.SocketPath)
		}
	}
	if jsonMode {
		fmt.Printf("{\"stopped\":%q,\"failed\":%q}\n", stopped, failed)
		if len(failed) > 0 {
			return 1
		}
		return 0
	}
	if len(stopped) == 0 && len(failed) == 0 {
		fmt.Println("No background services found.")
		return 0
	}
	for _, x := range stopped {
		fmt.Println("stopped", x)
	}
	for _, x := range failed {
		fmt.Println("failed ", x)
	}
	return 0
}
func ShutdownReason(reasons []string) string { return strings.Join(reasons, "; ") }
