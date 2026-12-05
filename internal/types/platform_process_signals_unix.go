//go:build !windows

package types

import (
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
)

var suspendSigintMu sync.Mutex
var suspendSigintChannel chan os.Signal

// StopOwnProcessGroup sends SIGTSTP to this process group.
func StopOwnProcessGroup() error {
	if err := syscall.Kill(0, syscall.SIGTSTP); err != nil {
		return fmt.Errorf("stopping the process group failed: %w", err)
	}
	return nil
}

// IgnoreSigintForSuspend captures SIGINT while the terminal session is suspended.
func IgnoreSigintForSuspend() error {
	suspendSigintMu.Lock()
	defer suspendSigintMu.Unlock()
	if suspendSigintChannel != nil {
		return nil
	}
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGINT)
	suspendSigintChannel = ch
	return nil
}

// RestoreDefaultSigint restores the default SIGINT disposition after resume.
func RestoreDefaultSigint() error {
	suspendSigintMu.Lock()
	defer suspendSigintMu.Unlock()
	if suspendSigintChannel != nil {
		signal.Stop(suspendSigintChannel)
		suspendSigintChannel = nil
	}
	signal.Reset(syscall.SIGINT)
	return nil
}
