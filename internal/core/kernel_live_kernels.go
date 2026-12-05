package core

import (
	"sync"
	"weak"
)

type liveKernelRegistry struct {
	sync.Mutex
	entries []weak.Pointer[Inner]
}

var processLiveKernels liveKernelRegistry

func add(inner *Inner) {
	if inner == nil {
		return
	}
	processLiveKernels.Lock()
	defer processLiveKernels.Unlock()
	liveKernelRegistryPrune()
	for _, w := range processLiveKernels.entries {
		if w.Value() == inner {
			return
		}
	}
	processLiveKernels.entries = append(processLiveKernels.entries, weak.Make(inner))
}
func remove(inner *Inner) {
	if inner == nil {
		return
	}
	processLiveKernels.Lock()
	defer processLiveKernels.Unlock()
	out := processLiveKernels.entries[:0]
	for _, w := range processLiveKernels.entries {
		v := w.Value()
		if v != nil && v != inner {
			out = append(out, w)
		}
	}
	processLiveKernels.entries = out
}
func liveKernelRegistryPrune() {
	out := processLiveKernels.entries[:0]
	for _, w := range processLiveKernels.entries {
		if w.Value() != nil {
			out = append(out, w)
		}
	}
	processLiveKernels.entries = out
}
func LiveKernelCount() int {
	processLiveKernels.Lock()
	defer processLiveKernels.Unlock()
	liveKernelRegistryPrune()
	return len(processLiveKernels.entries)
}
func ShutdownAllLiveKernels() {
	processLiveKernels.Lock()
	liveKernelRegistryPrune()
	snapshot := make([]*Inner, 0, len(processLiveKernels.entries))
	for _, w := range processLiveKernels.entries {
		if p := w.Value(); p != nil {
			snapshot = append(snapshot, p)
		}
	}
	processLiveKernels.Unlock()
	var wg sync.WaitGroup
	for _, inner := range snapshot {
		wg.Add(1)
		go func(i *Inner) {
			defer wg.Done()
			_, _ = i.shutdownForCleanup(KernelShutdownOptions{Snapshot: true, DrainHostRequests: false})
		}(inner)
	}
	wg.Wait()
}

func removeInner(inner *Inner) { remove(inner) }
