package daemon

import (
	"fmt"
	"log"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

// SetWorkerCallbacks installs the worker-owned callback set atomically.
// Callbacks are copied under wiringMu and always invoked after releasing it.
func (e *AgentSessionEngine) SetWorkerCallbacks(callbacks EngineCallbacks) {
	e.wiringMu.Lock()
	e.workerCallbacks = callbacks
	e.wiringMu.Unlock()
	if e.goalContinuation != nil {
		e.goalContinuation.SetCallbacks(func(work GoalTurnEndWork) error {
			if callbacks.GoalAdmission != nil {
				return callbacks.GoalAdmission(work)
			}
			return nil
		}, func() error {
			if callbacks.GoalQueuePurge != nil {
				return callbacks.GoalQueuePurge()
			}
			return nil
		})
	}
	if callbacks.GoalQueuePurge != nil {
		e.SetGoalQueuePurge(callbacks.GoalQueuePurge)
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

func (e *AgentSessionEngine) AdmitAutonomous(text string) error {
	if callback := e.WorkerCallbacks().AutonomousAdmission; callback != nil {
		var epoch uint64
		if e.autonomousContinuation != nil {
			epoch = e.autonomousContinuation.currentEpoch()
		}
		return callback(text, epoch)
	}
	return nil
}
func (e *AgentSessionEngine) PurgeAutonomousQueue() error {
	if callback := e.WorkerCallbacks().AutonomousQueuePurge; callback != nil {
		return callback()
	}
	return nil
}
func (e *AgentSessionEngine) ProbeGoalAdmission() bool {
	if callback := e.WorkerCallbacks().GoalAdmissionProbe; callback != nil {
		return callback()
	}
	return false
}
func (e *AgentSessionEngine) AdmitGoal(work any) error {
	return e.admitGoal(work, nil)
}

type goalAdmissionSnapshot struct {
	valid func() error
	admit func(GoalTurnEndWork) error
}

func (e *AgentSessionEngine) captureGoalAdmission() *goalAdmissionSnapshot {
	callbacks := e.WorkerCallbacks()
	snapshot := &goalAdmissionSnapshot{valid: callbacks.SessionValid}
	if callbacks.GoalAdmission != nil {
		snapshot.admit = func(work GoalTurnEndWork) error { return callbacks.GoalAdmission(work) }
	}
	return snapshot
}

func (e *AgentSessionEngine) admitGoal(work any, admission *goalAdmissionSnapshot) error {
	goalWork, ok := work.(GoalTurnEndWork)
	if !ok {
		return fmt.Errorf("invalid goal work")
	}
	if admission != nil && admission.valid != nil {
		if err := admission.valid(); err != nil {
			if admission.admit != nil {
				return admission.admit(goalWork)
			}
			ReleaseGoalContinuationHandle(goalWork.PendingHandle)
			return err
		}
	}
	e.refreshGoalContinuationWork()
	if e.goalContinuation == nil {
		return nil
	}
	if admission != nil {
		_, err := e.goalContinuation.deliver(goalWork, admission.admit)
		return err
	}
	_, err := e.goalContinuation.Deliver(goalWork)
	return err
}

func (e *AgentSessionEngine) refreshGoalContinuationWork() core.GoalContinuationBlockers {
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
	if e.children != nil && e.children.AnyChildBusy() {
		// A settled child may be handling a follow-up. Keep the delivery
		// gate closed too, even if the child started after the initial check.
		children = max(children, 1)
		e.retryGoalWhenChildrenIdle()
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
	return core.GoalContinuationBlockers{InputQueued: inputQueued, WorkUnsettled: children > 0 || awaitingReply > 0 || bash > 0}
}

// childBusyRecheck is how often a goal held by a busy child checks again. A child that replies
// wakes the parent sooner through its inbox.
const childBusyRecheck = 20 * time.Second

// retryGoalWhenChildrenIdle re-consults the goal later, because a child finishing a follow-up turn
// without replying fires no settle hook.
func (e *AgentSessionEngine) retryGoalWhenChildrenIdle() {
	if e.goalContinuation == nil || !e.goalChildBusyRetry.CompareAndSwap(false, true) {
		return
	}
	admission := e.captureGoalAdmission()
	time.AfterFunc(childBusyRecheck, func() {
		e.goalChildBusyRetry.Store(false)
		e.retryGoalContinuationWith(admission)
	})
}

// RetryGoalContinuation reevaluates queued-input, child, and bash gates after a lifecycle event.
func (e *AgentSessionEngine) RetryGoalContinuation() bool {
	return e.retryGoalContinuationWith(e.captureGoalAdmission())
}

func (e *AgentSessionEngine) retryGoalContinuationWith(admission *goalAdmissionSnapshot) bool {
	if admission.valid != nil {
		if err := admission.valid(); err != nil {
			return false
		}
	}
	if e.goalContinuation == nil || admission.admit == nil {
		return false
	}
	blockers := e.refreshGoalContinuationWork()
	minted := e.retryOwedGoalContinuationWith(blockers, admission)
	held, err := e.goalContinuation.RetryHeld()
	if err != nil {
		log.Printf("beehive: failed to admit held goal continuation: %v", err)
	}
	return minted || held
}
func (e *AgentSessionEngine) PurgeGoalQueue() error {
	if callback := e.WorkerCallbacks().GoalQueuePurge; callback != nil {
		return callback()
	}
	return nil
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
func (e *AgentSessionEngine) DispatchKernelNotice(notice core.KernelNotice) error {
	if callback := e.WorkerCallbacks().KernelNotice; callback != nil {
		return callback(notice)
	}
	return nil
}
func (e *AgentSessionEngine) DispatchBashConsumed(notice core.BashConsumedNotice) error {
	if callback := e.WorkerCallbacks().BashConsumed; callback != nil {
		if err := callback(notice); err != nil {
			return err
		}
	}
	e.RetryGoalContinuation()
	return nil
}
func (e *AgentSessionEngine) EmitWorkerProgressNote(message string, timestamp uint64) {
	if callback := e.WorkerCallbacks().ProgressNote; callback != nil {
		callback(message, timestamp)
	}
}
