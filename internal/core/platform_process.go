package core

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"
	"unsafe"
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
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return p.Signal(syscall.Signal(0)) == nil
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

// KillProcessTree signals the process group first, then the process itself.
func KillProcessTree(pid int) bool {
	if pid <= 0 {
		return false
	}
	if SignalProcessGroup(pid, SignalKill) {
		return true
	}
	return KillPID(pid, SignalKill)
}

// OpenPIDFD returns a kernel handle pinned to the process instance on Linux x86-64/aarch64.
func OpenPIDFD(pid uint32) (int, error) {
	if pid == 0 {
		return 0, syscall.EINVAL
	}
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		return 0, syscall.EOPNOTSUPP
	}
	fd, _, errno := syscall.Syscall(434, uintptr(pid), 0, 0)
	if errno != 0 {
		return 0, errno
	}
	return int(fd), nil
}

// PIDFDSignal signals the process instance pinned by OpenPIDFD.
func PIDFDSignal(fd int, signal Signal) bool {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		return false
	}
	sig := uintptr(syscall.SIGKILL)
	if signal == SignalTerm {
		sig = uintptr(syscall.SIGTERM)
	}
	_, _, errno := syscall.Syscall6(424, uintptr(fd), sig, 0, 0, 0, 0)
	return errno == 0
}

func ClosePIDFD(fd int) { _ = syscall.Close(fd) }

func TerminationSignalForState(state *os.ProcessState) (int, bool) {
	if state == nil {
		return 0, false
	}
	status, ok := state.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() {
		return 0, false
	}
	return int(status.Signal()), true
}

func NormalizedExitStatus(state *os.ProcessState) (int, bool) {
	if state == nil {
		return 0, false
	}
	if code := state.ExitCode(); code >= 0 {
		return code, true
	}
	if signal, ok := TerminationSignalForState(state); ok {
		return 128 + signal, true
	}
	return 0, false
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
	if pid <= 0 {
		return nil
	}
	if runtime.GOOS == "linux" && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64") {
		fd, err := OpenPIDFD(uint32(pid))
		if err == nil {
			defer ClosePIDFD(fd)
			return waitPIDFD(ctx, fd)
		}
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		if !errors.Is(err, syscall.EOPNOTSUPP) && !errors.Is(err, syscall.ENOSYS) {
			return err
		}
	}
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

type pollFD struct {
	fd      int32
	events  int16
	revents int16
}

func waitPIDFD(ctx context.Context, fd int) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		poll := pollFD{fd: int32(fd), events: 1}
		_, _, errno := syscall.Syscall(syscall.SYS_POLL, uintptr(unsafe.Pointer(&poll)), 1, 20)
		if errno == 0 && poll.revents != 0 {
			return nil
		}
		if errno != 0 && errno != syscall.EINTR {
			return errno
		}
	}
}
