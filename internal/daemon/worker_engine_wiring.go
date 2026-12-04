package daemon

import "sync"

// EngineCallbacks are the worker-owned hooks installed on a session engine.
type EngineCallbacks struct {
	AutonomousAdmission  func(string)
	AutonomousQueuePurge func()
	GoalAdmissionProbe   func() bool
	GoalAdmission        func(any)
	GoalQueuePurge       func()
	LateAgentMessage     func(string, string)
	KernelNotice         func(string)
}

type WiredAgentEngine struct {
	mu        sync.RWMutex
	callbacks EngineCallbacks
}

// SetWorkerCallbacks atomically installs the queue and event hooks owned by the worker.
func (e *WiredAgentEngine) SetWorkerCallbacks(callbacks EngineCallbacks) {
	e.mu.Lock()
	e.callbacks = callbacks
	e.mu.Unlock()
}

// WorkerCallbacks returns a snapshot so callback invocation never holds the engine lock.
func (e *WiredAgentEngine) WorkerCallbacks() EngineCallbacks {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.callbacks
}
