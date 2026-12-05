package daemon

import (
	"github.com/csmoke66/beehive/internal/core"
)

// SetWorkerCallbacks installs the worker-owned callback set atomically.
// Callbacks are copied under wiringMu and always invoked after releasing it.
func (e *AgentSessionEngine) SetWorkerCallbacks(callbacks EngineCallbacks) {
	e.wiringMu.Lock()
	e.workerCallbacks = callbacks
	e.wiringMu.Unlock()
	if e.goalContinuation != nil {
		e.goalContinuation.SetCallbacks(func(work GoalTurnEndWork) {
			if callbacks.GoalAdmission != nil {
				callbacks.GoalAdmission(work)
			}
		}, func() {
			if callbacks.GoalQueuePurge != nil {
				callbacks.GoalQueuePurge()
			}
		})
	}
	if callbacks.GoalQueuePurge != nil {
		e.SetSessionEngineHooks(callbacks.GoalQueuePurge, nil)
	}
	if callbacks.SummaryDelta != nil {
		e.SetCompactionSummarySink(func(delta string) bool { callbacks.SummaryDelta(delta); return true })
	}
	if callbacks.ProgressNote != nil {
		e.SetRLMProgressNoteEmit(func(message string, timestamp uint64) {
			callbacks.ProgressNote(message, timestamp)
		})
	}
}

// WorkerCallbacks returns a snapshot of the installed worker callbacks.
func (e *AgentSessionEngine) WorkerCallbacks() EngineCallbacks {
	e.wiringMu.RLock()
	callbacks := e.workerCallbacks
	e.wiringMu.RUnlock()
	return callbacks
}

func (e *AgentSessionEngine) AdmitAutonomous(text string) {
	if callback := e.WorkerCallbacks().AutonomousAdmission; callback != nil {
		callback(text)
	}
}
func (e *AgentSessionEngine) PurgeAutonomousQueue() {
	if callback := e.WorkerCallbacks().AutonomousQueuePurge; callback != nil {
		callback()
	}
}
func (e *AgentSessionEngine) ProbeGoalAdmission() bool {
	if callback := e.WorkerCallbacks().GoalAdmissionProbe; callback != nil {
		return callback()
	}
	return false
}
func (e *AgentSessionEngine) AdmitGoal(work any) {
	goalWork, ok := work.(GoalTurnEndWork)
	if !ok {
		return
	}
	e.refreshGoalContinuationWork()
	if e.goalContinuation != nil {
		e.goalContinuation.Deliver(goalWork)
	}
}

func (e *AgentSessionEngine) refreshGoalContinuationWork() bool {
	callbacks := e.WorkerCallbacks()
	inputQueued := callbacks.GoalAdmissionProbe != nil && callbacks.GoalAdmissionProbe()
	var children uint64
	if e.children != nil {
		for _, child := range e.children.List() {
			if child.State.IsRunning() {
				children++
			}
		}
	}
	var awaitingReply uint64
	if e.children != nil && e.children.AnyAwaitingReply() {
		awaitingReply = 1
	}
	var bash uint64
	if handles := e.BuiltHandles(); handles != nil && handles.BackgroundBashProbe != nil {
		if count := handles.BackgroundBashProbe(); count > 0 {
			bash = uint64(count)
		}
	}
	if e.goalContinuation != nil {
		e.goalContinuation.UpdateWork(inputQueued, children, bash)
		e.goalContinuation.UpdateAwaitingChildReplies(awaitingReply)
	}
	return inputQueued || children > 0 || awaitingReply > 0 || bash > 0
}

// RetryGoalContinuation reevaluates queued-input, child, and bash gates after a lifecycle event.
func (e *AgentSessionEngine) RetryGoalContinuation() bool {
	if e.goalContinuation == nil || e.WorkerCallbacks().GoalAdmission == nil {
		return false
	}
	workUnsettled := e.refreshGoalContinuationWork()
	minted := e.retryOwedGoalContinuation(workUnsettled)
	held := e.goalContinuation.RetryHeld()
	return minted || held
}
func (e *AgentSessionEngine) PurgeGoalQueue() {
	if callback := e.WorkerCallbacks().GoalQueuePurge; callback != nil {
		callback()
	}
}
func (e *AgentSessionEngine) EmitLateAgentMessage(toolCallID, message string) {
	if callback := e.WorkerCallbacks().LateAgentMessage; callback != nil {
		callback(toolCallID, message)
	}
}
func (e *AgentSessionEngine) HasRegisteredJobs() bool {
	if callback := e.WorkerCallbacks().RegisteredJobsProbe; callback != nil {
		return callback()
	}
	return false
}
func (e *AgentSessionEngine) EmitSummaryDelta(delta string) {
	if callback := e.WorkerCallbacks().SummaryDelta; callback != nil {
		callback(delta)
	}
}
func (e *AgentSessionEngine) EmitRefinementCompletion(pending RefinementPending) {
	if callback := e.WorkerCallbacks().RefinementCompletion; callback != nil {
		callback(pending)
	}
}
func (e *AgentSessionEngine) DispatchKernelNotice(notice core.KernelNotice) {
	if callback := e.WorkerCallbacks().KernelNotice; callback != nil {
		callback(notice)
	}
}
func (e *AgentSessionEngine) DispatchBashConsumed(notice core.BashConsumedNotice) {
	if callback := e.WorkerCallbacks().BashConsumed; callback != nil {
		callback(notice)
	}
	e.RetryGoalContinuation()
}
func (e *AgentSessionEngine) EmitWorkerProgressNote(message string, timestamp uint64) {
	if callback := e.WorkerCallbacks().ProgressNote; callback != nil {
		callback(message, timestamp)
	}
}

// NextRosterDeltaSequence returns the next worker-local roster update sequence.
func (e *AgentSessionEngine) NextRosterDeltaSequence() uint64 {
	return e.rosterDeltaSequence.Add(1)
}
