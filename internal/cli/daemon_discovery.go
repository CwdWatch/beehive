package cli

import (
	"os"
	"path/filepath"
	"strings"
)

type DaemonStateRoot struct{ Path string }

func StateRootMatches(root DaemonStateRoot, socket string) bool {
	r, e := filepath.Abs(root.Path)
	if e != nil {
		return false
	}
	p, e := filepath.Abs(socket)
	if e != nil {
		return false
	}
	rel, e := filepath.Rel(r, p)
	return e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}
func DiscoverDaemonSocketFiles(root string) []string {
	matches, _ := filepath.Glob(filepath.Join(root, "**", "*.sock"))
	if len(matches) == 0 {
		matches, _ = filepath.Glob(filepath.Join(root, "*.sock"))
	}
	return matches
}
func DefaultDaemonSocketPath() string {
	if p := os.Getenv(EnvDaemonSocket); p != "" {
		return ExpandTildePath(p)
	}
	return filepath.Join(os.TempDir(), "beehive-"+os.Getenv("UID"), "daemon.sock")
}

func DiscoverDaemonInfos(app, root, defaultSocket string) []DaemonInfo {
	processes := ScanListeningDaemons(app)
	result := make([]DaemonInfo, 0, len(processes))
	seen := map[string]bool{}
	for _, p := range processes {
		if !StateRootMatches(DaemonStateRoot{root}, p.SocketPath) {
			continue
		}
		pid := int(p.PID)
		result = append(result, DaemonInfo{SocketPath: p.SocketPath, PID: &pid, Status: DaemonCurrent, IsDefault: p.SocketPath == defaultSocket, UptimeSeconds: p.UptimeSeconds})
		seen[p.SocketPath] = true
	}
	for _, socket := range DiscoverDaemonSocketFiles(root) {
		if !seen[socket] {
			result = append(result, DaemonInfo{SocketPath: socket, Status: DaemonOrphanFile, IsDefault: socket == defaultSocket})
		}
	}
	return result
}
