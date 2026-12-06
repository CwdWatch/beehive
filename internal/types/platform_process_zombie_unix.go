//go:build !darwin && !windows

package types

import (
	"os/exec"
	"strconv"
	"strings"
)

func processIsZombie(pid uint32) bool {
	out, e := exec.Command("ps", "-p", strconv.FormatUint(uint64(pid), 10), "-o", "stat=").Output()
	return e == nil && strings.HasPrefix(strings.TrimSpace(string(out)), "Z")
}
