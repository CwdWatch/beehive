//go:build !windows

package types

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

func processPIDExists(pid uint32) bool {
	if pid == 0 || uint64(pid) > uint64(^uint32(0)>>1) {
		return false
	}
	e := syscall.Kill(int(pid), 0)
	return e == nil || e == syscall.EPERM
}
func processIsZombie(pid uint32) bool {
	out, e := exec.Command("ps", "-p", strconv.FormatUint(uint64(pid), 10), "-o", "stat=").Output()
	return e == nil && strings.HasPrefix(strings.TrimSpace(string(out)), "Z")
}
func processExecutablePathFallback(pid uint32) string {
	out, e := exec.Command("ps", "-p", strconv.FormatUint(uint64(pid), 10), "-o", "comm=").Output()
	if e != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
