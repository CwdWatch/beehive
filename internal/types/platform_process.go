package types

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

func ProcessStartID(pid uint32) *string {
	if pid == 0 {
		return nil
	}
	if b, e := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); e == nil {
		s := string(b)
		i := strings.LastIndex(s, ")")
		if i >= 0 {
			fields := strings.Fields(s[i+1:])
			if len(fields) >= 20 && fields[19] != "" {
				x := "proc:" + fields[19]
				return &x
			}
		}
	}
	return platformProcessStartID(pid)
}

func ProcessExecutablePath(pid uint32) string {
	if pid == 0 {
		return ""
	}
	if p, e := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); e == nil {
		return p
	}
	return processExecutablePathFallback(pid)
}
func IsProcessAlive(pid uint32) bool {
	if pid == 0 {
		return false
	}
	if _, e := os.Stat(fmt.Sprintf("/proc/%d", pid)); e == nil {
		if b, e := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid)); e == nil {
			for _, line := range strings.Split(string(b), "\n") {
				if strings.HasPrefix(line, "State:") {
					state := strings.TrimSpace(strings.TrimPrefix(line, "State:"))
					return !strings.HasPrefix(state, "Z") && !strings.HasPrefix(state, "X")
				}
			}
		}
		return true
	}
	return processPIDExists(pid) && !processIsZombie(pid)
}
func ParseProcessID(s string) uint32 { n, _ := strconv.ParseUint(s, 10, 32); return uint32(n) }
