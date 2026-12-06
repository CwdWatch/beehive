package core

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

// provisionerState serializes publication and invalidation of one session's boot.
type provisionerState struct {
	mu              sync.Mutex
	manager         *ReplKernelManager
	boot            *provisionerBoot
	disposed        bool
	disposeSnapshot bool
	generation      uint64
	lastRestore     *RestoreResult
	stopGate        chan struct{}
	pendingBoots    map[*provisionerBoot]struct{}
}
type provisionerBoot struct {
	generation  uint64
	gate        <-chan struct{}
	done        chan struct{}
	cancel      *AbortSignal
	progress    KernelBootstrapProgressHandler
	listeners   []KernelBootstrapProgressHandler
	lastMessage string
	manager     *ReplKernelManager
	err         error
}

type bootSettlement struct {
	shutdownManager *ReplKernelManager
	killManager     *ReplKernelManager
	snapshot        bool
	err             error
}

// settleBootPublication decides whether a completed boot may publish its kernel,
// or must tear it down because dispose or kill invalidated that generation.
func (s *provisionerState) failedBootSnapshot(boot *provisionerBoot) bool {
	// Dispose also aborts boot.cancel; Kill is distinguished by its slot and generation changes.
	if s.boot != boot || s.generation != boot.generation {
		return false
	}
	if s.disposed {
		return s.disposeSnapshot
	}
	return true
}

func (s *provisionerState) settleBootPublication(boot *provisionerBoot, manager *ReplKernelManager, err error) bootSettlement {
	live := s.boot == boot && s.generation == boot.generation && !s.disposed
	if live && err == nil {
		s.manager = manager
		boot.manager = manager
		return bootSettlement{err: err}
	}
	if !live && manager != nil {
		if s.boot != boot || s.generation != boot.generation {
			return bootSettlement{killManager: manager, err: fmt.Errorf("Kernel provisioner killed during startup")}
		}
		if s.disposed {
			return bootSettlement{shutdownManager: manager, snapshot: s.disposeSnapshot, err: fmt.Errorf("Kernel provisioner disposed during startup")}
		}
		return bootSettlement{killManager: manager, err: fmt.Errorf("Kernel provisioner killed during startup")}
	}
	return bootSettlement{err: err}
}

var kernelBootPermits struct {
	sync.Once
	sem chan struct{}
}

func kernelBootConcurrency() int {
	n := 4
	if runtime.NumCPU() > 2 {
		n = runtime.NumCPU() * 2
	}
	if n > 16 {
		n = 16
	}
	raw, ok := os.LookupEnv("BEEHIVE_MAX_CONCURRENT_KERNEL_BOOTS")
	if ok && raw != "" && strings.Trim(raw, "0123456789") == "" {
		if v, e := strconv.ParseUint(raw, 10, strconv.IntSize); e == nil && v > 0 {
			if v > 64 {
				v = 64
			}
			n = int(v)
		}
	}
	return n
}
func acquireKernelBootPermit(signal *AbortSignal) bool {
	kernelBootPermits.Do(func() { kernelBootPermits.sem = make(chan struct{}, kernelBootConcurrency()) })
	if signal == nil {
		kernelBootPermits.sem <- struct{}{}
		return true
	}
	select {
	case kernelBootPermits.sem <- struct{}{}:
		return true
	case <-signal.Cancelled():
		return false
	}
}
func releaseKernelBootPermit() { <-kernelBootPermits.sem }
func waitAbort(signal *AbortSignal, done <-chan struct{}) bool {
	if signal == nil {
		<-done
		return false
	}
	select {
	case <-done:
		return false
	case <-signal.Cancelled():
		return true
	}
}
func normalizedProvisionerError(err error) string {
	if err == nil {
		return ""
	}
	return strings.TrimSpace(err.Error())
}
