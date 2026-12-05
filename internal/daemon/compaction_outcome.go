package daemon

import "time"

// CompactionOutcomeKind classifies why an automatic compaction did not succeed.
type CompactionOutcomeKind string

const (
	CompactionSkipped   CompactionOutcomeKind = "skipped"
	CompactionFailed    CompactionOutcomeKind = "failed"
	CompactionCancelled CompactionOutcomeKind = "cancelled"
)

// CompactionOutcomeReason identifies which path requested the compaction.
type CompactionOutcomeReason string

const (
	CompactionThreshold CompactionOutcomeReason = "threshold"
	CompactionOverflow  CompactionOutcomeReason = "overflow"
	CompactionRequested CompactionOutcomeReason = "requested"
)

// UnsuccessfulCompactionEvents returns the durable disclosure and terminal event
// in wire order. Cancellation records no user-facing error message.
func UnsuccessfulCompactionEvents(reason CompactionOutcomeReason, kind CompactionOutcomeKind, message string) (map[string]any, map[string]any) {
	aborted := kind == CompactionCancelled
	var text, severity *string
	if kind == CompactionSkipped {
		text = &message
		warning := "warning"
		severity = &warning
	}
	if kind == CompactionFailed {
		text = &message
	}
	row := map[string]any{
		"customType": "compaction_outcome",
		"content":    message,
		"display":    true,
		"details":    map[string]any{"reason": string(reason), "outcome": string(kind)},
		"timestamp":  uint64(time.Now().UnixMilli()),
	}
	event := CompactionEndUnsuccessful(string(reason), aborted, text, severity, nil)
	return row, event
}
