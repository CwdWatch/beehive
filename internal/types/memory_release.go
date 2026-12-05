package types

import "runtime/debug"

// CapThreadArenas has no Go equivalent: Go allocations use the Go runtime heap,
// not glibc's per-thread malloc arenas.
func CapThreadArenas() {}

// TrimFreedHeap returns unreachable Go heap pages to the operating system.
func TrimFreedHeap() { debug.FreeOSMemory() }

// TrimFreedHeapIfLarge avoids the forced GC/trim for small transient phases.
func TrimFreedHeapIfLarge(bytes int) {
	if bytes >= 1<<20 {
		TrimFreedHeap()
	}
}
