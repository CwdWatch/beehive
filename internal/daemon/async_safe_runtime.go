package daemon

import "sync"

// AsyncSafeRuntime arranges for a blocking runtime shutdown to happen away
// from the caller. The owned runtime remains available until Close is called.
type AsyncSafeRuntime[T any] struct {
	Runtime T
	close   func(T)
	once    sync.Once
}

// NewAsyncSafeRuntime wraps a runtime and its blocking shutdown operation.
func NewAsyncSafeRuntime[T any](runtime T, closeRuntime func(T)) *AsyncSafeRuntime[T] {
	return &AsyncSafeRuntime[T]{Runtime: runtime, close: closeRuntime}
}

// Close shuts the runtime down on a dedicated goroutine, so callers in an
// async execution context never block while its workers drain.
func (r *AsyncSafeRuntime[T]) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		if r.close == nil {
			return
		}
		closeRuntime := r.close
		r.close = nil
		runtime := r.Runtime
		go closeRuntime(runtime)
	})
}
