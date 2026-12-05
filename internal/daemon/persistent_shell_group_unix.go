//go:build unix

package daemon

import (
	"errors"
	"syscall"
)

func processGroupExists(pgid int) bool {
	if pgid <= 0 {
		return false
	}
	err := syscall.Kill(-pgid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func signalProcessGroup(pgid int, force bool) bool {
	if pgid <= 0 {
		return false
	}
	signal := syscall.SIGTERM
	if force {
		signal = syscall.SIGKILL
	}
	return syscall.Kill(-pgid, signal) == nil
}
