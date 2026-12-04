package core

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"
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

func SetNewSession(cmd *exec.Cmd) {
	if runtime.GOOS != "windows" {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	}
}
func ProcessGroupExists(pgid int) (bool, error) {
	if pgid <= 1 {
		return false, nil
	}
	err := syscall.Kill(-pgid, 0)
	if err == nil {
		return true, nil
	}
	if err == syscall.ESRCH {
		return false, nil
	}
	return false, err
}
func SignalProcessGroup(pgid int, signal Signal) bool {
	if pgid <= 1 {
		return false
	}
	sig := syscall.SIGKILL
	if signal == SignalTerm {
		sig = syscall.SIGTERM
	}
	return syscall.Kill(-pgid, sig) == nil
}
func KillProcessGroupOrPID(pgid, pid int, signal Signal) bool {
	if pgid > 1 && SignalProcessGroup(pgid, signal) {
		return true
	}
	return KillPID(pid, signal)
}
func TerminationSignal(code int) int {
	if code >= 0 {
		return 0
	}
	return -code
}
func RaiseOpenFileLimit() (uint64, error) {
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
		return 0, err
	}
	if limit.Cur < limit.Max {
		limit.Cur = limit.Max
		if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
			return 0, err
		}
	}
	return limit.Cur, nil
}
func WaitForExit(ctx context.Context, pid int) error {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if !PIDExists(pid) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
