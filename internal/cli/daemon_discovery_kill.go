package cli

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// KillDaemon terminates a discovered process only after validating its PID.
func KillDaemon(pid int) error {
	if pid <= 1 || pid == os.Getpid() {
		return os.ErrPermission
	}
	p, e := os.FindProcess(pid)
	if e != nil {
		return e
	}
	return p.Kill()
}
func ParsePIDFile(path string) (int, error) {
	b, e := os.ReadFile(path)
	if e != nil {
		return 0, e
	}
	return strconv.Atoi(strings.TrimSpace(string(b)))
}
func ProcessAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}
