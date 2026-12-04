package core

import (
	"os"
	"os/exec"
	"runtime"
	"syscall"
)

type Signal int

const (
	SignalTerm Signal = iota
	SignalKill
)

func SetNewProcessGroup(cmd *exec.Cmd) {
	if runtime.GOOS != "windows" {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
}
func SetNoWindow(_ *exec.Cmd) {}
func KillPID(pid int, signal Signal) bool {
	if pid <= 0 {
		return false
	}
	p, e := os.FindProcess(pid)
	if e != nil {
		return false
	}
	var s os.Signal = os.Kill
	if signal == SignalTerm {
		s = syscall.SIGTERM
	}
	return p.Signal(s) == nil
}
func PIDExists(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, e := os.FindProcess(pid)
	if e != nil {
		return false
	}
	e = p.Signal(syscall.Signal(0))
	return e == nil || e == os.ErrPermission
}
func NormalizedExitCode(code int) int {
	if code < 0 {
		return 1
	}
	return code
}
func CurrentUserID() uint32 {
	if runtime.GOOS == "windows" {
		return 0
	}
	return uint32(os.Getuid())
}
