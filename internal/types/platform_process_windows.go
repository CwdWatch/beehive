//go:build windows

package types

import (
	"os"
	"syscall"
)

func processPIDExists(pid uint32) bool {
	if pid == 0 {
		return false
	}
	p, e := os.FindProcess(int(pid))
	if e != nil {
		return false
	}
	return p.Signal(syscall.Signal(0)) == nil
}
func processIsZombie(uint32) bool                 { return false }
func processExecutablePathFallback(uint32) string { return "" }
