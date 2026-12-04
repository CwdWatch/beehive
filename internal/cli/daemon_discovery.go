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
