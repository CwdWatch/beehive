package daemon

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"
)

// stopOwnedWorkerWithoutStartID only signals a retained OS handle, never a PID.
func (s *Supervisor) stopOwnedWorkerWithoutStartID(ctx context.Context, w *ResidentWorker, descriptor WorkerDescriptor) bool {
	if ctx.Err() != nil || runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		return false
	}
	w.mu.Lock()
	owned := w.ownedProcess
	if owned == nil || owned.child == nil || !sameWorkerGeneration(descriptor, w.Descriptor) || !sameWorkerGeneration(descriptor, owned.descriptor) || uint64(owned.child.ID()) != descriptor.PID {
		w.mu.Unlock()
		return false
	}
	process, ok := owned.child.Child.(*operatingSystemWorker)
	if !ok {
		w.mu.Unlock()
		return false
	}
	err := process.command.Process.WithHandle(func(handle uintptr) {
		signalReapPidfd(int(handle), syscall.SIGTERM)
	})
	w.mu.Unlock()
	if err != nil && !errors.Is(err, os.ErrProcessDone) {
		return false
	}
	go process.Wait()
	timer := time.NewTimer(reapTermGrace)
	defer timer.Stop()
	select {
	case <-process.Done():
	case <-ctx.Done():
		return false
	case <-timer.C:
		w.mu.Lock()
		if ctx.Err() != nil || owned != w.ownedProcess || !sameWorkerGeneration(descriptor, w.Descriptor) {
			w.mu.Unlock()
			return false
		}
		err := process.command.Process.WithHandle(func(handle uintptr) {
			signalReapPidfd(int(handle), syscall.SIGKILL)
		})
		w.mu.Unlock()
		if err != nil && !errors.Is(err, os.ErrProcessDone) {
			return false
		}
		timer.Reset(reapKillVerify)
		select {
		case <-process.Done():
		case <-ctx.Done():
			return false
		case <-timer.C:
			return false
		}
	}
	err = process.Wait()
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return owned == w.ownedProcess && sameWorkerGeneration(descriptor, w.Descriptor)
}
