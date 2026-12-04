package core

// QueuedGoalContextPurge removes a continuation queued behind a goal completion.
type QueuedGoalContextPurge func()

// CronMutationHook notifies a scheduler after a heartbeat mutation.
type CronMutationHook func(any, bool)

// SessionRuntime contains session-scoped goal and scheduler state.
type SessionRuntime struct {
	GoalDriver        any
	CronStore         any
	ActiveSessionID   string
	Binding           any
	GoalCompletePurge QueuedGoalContextPurge
	CronMutationHook  CronMutationHook
}

func (r *SessionRuntime) SetGoalCompletePurge(purge QueuedGoalContextPurge) {
	r.GoalCompletePurge = purge
}
func (r *SessionRuntime) SetCronMutationHook(hook CronMutationHook) { r.CronMutationHook = hook }
