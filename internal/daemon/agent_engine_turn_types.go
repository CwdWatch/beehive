package daemon

// TurnAdmission specifies whether an attempt introduces a new user prompt.
type TurnAdmission uint8

const (
	FreshPrompt TurnAdmission = iota
	ContinueTurn
)

// BoundaryRun is the result of consuming turn-boundary work.
type BoundaryRun struct {
	Disposition BoundaryDisposition
	Compacted   bool
}
type BoundaryDisposition uint8

const (
	BoundaryProceed BoundaryDisposition = iota
	BoundaryStoppedForCompaction
	BoundaryCancelled
)

// TurnResult distinguishes settled turns from cancellation, queued acceptance, and errors.
type TurnResult struct {
	Kind      TurnResultKind
	Assistant any
	Err       string
}
type TurnResultKind uint8

const (
	AgentTurnSettled TurnResultKind = iota
	AgentTurnAborted
	AgentTurnQueued
	AgentTurnFailed
)

// RetryEvent describes an attempt transition surfaced to a session client.
type RetryEvent struct {
	Start         bool
	Attempt       uint32
	MaxAttempts   uint32
	DelayMS       uint64
	ErrorMessage  string
	Reason        string
	Aborted       bool
	Success       bool
	FinalError    string
	RestoredModel string
}

// RetryNotification produces the stable engine wire projection.
func RetryNotification(event RetryEvent) map[string]any {
	if event.Start {
		return map[string]any{"type": "auto_retry_start", "attempt": event.Attempt, "maxAttempts": event.MaxAttempts, "delayMs": event.DelayMS, "errorMessage": event.ErrorMessage, "reason": event.Reason}
	}
	return map[string]any{"type": "auto_retry_end", "aborted": event.Aborted, "success": event.Success, "attempt": event.Attempt, "finalError": event.FinalError, "restoredModel": event.RestoredModel}
}
