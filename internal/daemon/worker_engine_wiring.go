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
	RegisteredJobsProbe  func() bool
	SummaryDelta         func(string)
	RefinementCompletion func()
	KernelNotice         func(any)
	BashConsumed         func(any)
	ProgressNote         func(string, uint64)
}

// EngineWiring contains the worker-owned operations captured by engine callbacks.
// Implementations perform the corresponding queue, event, journal, or store operation.
type EngineWiring struct {
	AutonomousAdmission  func(string)
	AutonomousQueuePurge func()
	GoalAdmissionProbe   func() bool
	GoalAdmission        func(any)
	GoalQueuePurge       func()
	LateAgentMessage     func(string, string)
	RegisteredJobsProbe  func() bool
	SummaryDelta         func(string)
	RefinementCompletion func()
	SessionClosed        func() bool
	InboxEnabled         func() bool
	AdmitInboxNotice     func(any) bool
	AdmitKernelNotice    func(any)
	WithdrawBashNotice   func(any)
	ProgressNote         func(string, uint64)
}

// WireAgentEngine installs the worker-owned routing seams on a newly built engine.
// Inbox notices fall back to a full kernel notice if inbox admission races retirement.
func WireAgentEngine(engine *WiredAgentEngine, wiring EngineWiring) {
	callbacks := EngineCallbacks{
		AutonomousAdmission:  wiring.AutonomousAdmission,
		AutonomousQueuePurge: wiring.AutonomousQueuePurge,
		GoalAdmissionProbe:   wiring.GoalAdmissionProbe,
		GoalAdmission:        wiring.GoalAdmission,
		GoalQueuePurge:       wiring.GoalQueuePurge,
		LateAgentMessage:     wiring.LateAgentMessage,
		RegisteredJobsProbe:  wiring.RegisteredJobsProbe,
		SummaryDelta:         wiring.SummaryDelta,
		RefinementCompletion: wiring.RefinementCompletion,
		ProgressNote:         wiring.ProgressNote,
	}
	callbacks.KernelNotice = func(notice any) {
		if wiring.SessionClosed != nil && wiring.SessionClosed() {
			return
		}
		if wiring.InboxEnabled != nil && wiring.InboxEnabled() && wiring.AdmitInboxNotice != nil && wiring.AdmitInboxNotice(notice) {
			return
		}
		if wiring.SessionClosed == nil || !wiring.SessionClosed() {
			if wiring.AdmitKernelNotice != nil {
				wiring.AdmitKernelNotice(notice)
			}
		}
	}
	callbacks.BashConsumed = func(notice any) {
		if wiring.WithdrawBashNotice != nil {
			wiring.WithdrawBashNotice(notice)
		}
	}
	engine.SetWorkerCallbacks(callbacks)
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
