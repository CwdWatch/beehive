//go:build windows

package daemon

import (
	"os/exec"
	"strconv"
	"strings"
)

func processGroupExists(pid int) bool {
	if pid <= 0 {
		return false
	}
	output, err := exec.Command("tasklist.exe", "/FI", "PID eq "+strconv.Itoa(pid), "/FO", "CSV", "/NH").Output()
	return err == nil && strings.Contains(string(output), `"`+strconv.Itoa(pid)+`"`)
}

func signalProcessGroup(pid int, force bool) bool {
	if pid <= 0 {
		return false
	}
	args := []string{"/PID", strconv.Itoa(pid), "/T"}
	if force {
		args = append(args, "/F")
	}
	return exec.Command("taskkill.exe", args...).Run() == nil
}
