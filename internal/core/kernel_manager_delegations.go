package core

import "sync/atomic"

func (m *ReplKernelManager) waitForProtocolRepair(signal *AbortSignal) error {
	return m.inner.waitForProtocolRepair(signal)
}
func (m *ReplKernelManager) scheduleSnapshot() {
	inner := m.inner
	if inner != nil {
		go inner.scheduleSnapshot()
	}
}
func (m *ReplKernelManager) captureSnapshot(timeout *uint64, prune bool) *SnapshotResult {
	return m.inner.captureSnapshot(timeout, prune)
}
func (m *ReplKernelManager) performRestore(protocolRepair bool) *RestoreResult {
	return m.inner.performRestore(protocolRepair)
}
func (m *ReplKernelManager) waitForActiveExecutionToClearForReuse(signal *AbortSignal) error {
	return m.inner.waitForActiveExecutionToClearForReuse(signal)
}
func (m *ReplKernelManager) ensureKernelRebootstrapped(signal *AbortSignal) error {
	return m.inner.ensureKernelRebootstrapped(signal)
}
func (m *ReplKernelManager) supersedeProtocolRepair() { m.inner.supersedeProtocolRepair() }
func (i *Inner) asManager() *ReplKernelManager        { return &ReplKernelManager{inner: i} }
func (i *Inner) enqueueRequest(request Request, options ExecuteOptions, timeout *uint64) (InternalExecuteResult, error) {
	manager := i.asManager()
	return manager.enqueueRequest(request, options, timeout)
}
func completeWaiter[T any](channel <-chan T, aborted <-chan struct{}) (T, bool) {
	var zero T
	select {
	case v, ok := <-channel:
		return v, ok
	case <-aborted:
		return zero, false
	}
}

var _ atomic.Bool
