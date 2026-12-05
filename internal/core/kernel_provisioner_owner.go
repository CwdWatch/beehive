package core

import (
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
	done        chan struct{}
	cancel      *AbortSignal
	progress    KernelBootstrapProgressHandler
	listeners   []KernelBootstrapProgressHandler
	lastMessage string
	manager     *ReplKernelManager
	err         error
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
	if ok && raw != "" {
		if v, e := strconv.Atoi(raw); e == nil && v > 0 {
			n = v
			if n > 64 {
				n = 64
			}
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
