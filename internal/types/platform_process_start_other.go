//go:build !darwin

package types

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
)

func platformProcessStartID(pid uint32) *string {
	if !processPIDExists(pid) {
		return nil
	}
	cmd := exec.Command("ps", "-p", strconv.FormatUint(uint64(pid), 10), "-o", "lstart=")
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LC_TIME=C", "LANG=C", "TZ=UTC")
	out, e := cmd.Output()
	if e != nil {
		return nil
	}
	v := strings.TrimSpace(string(out))
	if v == "" {
		return nil
	}
	x := "ps:" + v
	return &x
}
