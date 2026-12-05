package daemon

import (
	"encoding/json"
	"fmt"
)

// CompactionStartEvent creates the load-start event with optional instructions.
func CompactionStartEvent(reason string, instructions *string) map[string]any {
	event := map[string]any{"type": "compaction_start", "reason": reason}
	if instructions != nil {
		event["customInstructions"] = *instructions
	}
	return event
}

// CompactionSummaryDeltaEvent returns one ephemeral summarizer text frame.
func CompactionSummaryDeltaEvent(delta string) map[string]any {
	return map[string]any{"type": "compaction_summary_delta", "delta": delta}
}

// CompactionEndSuccess builds the client-facing successful terminal event.
func CompactionEndSuccess(reason string, result any, willRetry bool, instructions *string) map[string]any {
	event := map[string]any{"type": "compaction_end", "reason": reason, "result": result, "aborted": false, "willRetry": willRetry}
	if instructions != nil {
		event["customInstructions"] = *instructions
	}
	return event
}

// CompactionEndUnsuccessful builds the unsuccessful terminal event; omitted fields stay absent.
func CompactionEndUnsuccessful(reason string, aborted bool, message, severity, instructions *string) map[string]any {
	event := map[string]any{"type": "compaction_end", "reason": reason, "aborted": aborted, "willRetry": false}
	if message != nil {
		event["errorMessage"] = *message
	}
	if severity != nil {
		event["errorSeverity"] = *severity
	}
	if instructions != nil {
		event["customInstructions"] = *instructions
	}
	return event
}

// CompactionEndEvent maps one manual compaction outcome to its terminal event.
func CompactionEndEvent(outcome CompactionOutcome, instructions *string) (map[string]any, error) {
	switch outcome.Kind {
	case "compacted":
		if outcome.Run == nil {
			return nil, fmt.Errorf("compaction completed without a result")
		}
		result, err := CompactionResultValue(outcome.Run.Result, outcome.Run.Entry)
		if err != nil {
			return nil, fmt.Errorf("build compaction result: %w", err)
		}
		return CompactionEndSuccess("manual", result, false, instructions), nil
	case "skipped":
		message, severity := outcome.Message, "warning"
		return CompactionEndUnsuccessful("manual", false, &message, &severity, instructions), nil
	case "failed":
		message, severity := "Compaction failed: "+outcome.Error, "error"
		return CompactionEndUnsuccessful("manual", false, &message, &severity, instructions), nil
	case "aborted", "cancelled":
		severity := "error"
		return CompactionEndUnsuccessful("manual", true, nil, &severity, instructions), nil
	default:
		return nil, fmt.Errorf("unknown compaction outcome: %s", outcome.Kind)
	}
}

// CompactionResultValue builds the client-facing result and includes stored details when present.
func CompactionResultValue(result, entry json.RawMessage) (json.RawMessage, error) {
	var source map[string]json.RawMessage
	if err := json.Unmarshal(result, &source); err != nil {
		return nil, err
	}
	value := make(map[string]json.RawMessage, 4)
	for _, key := range []string{"summary", "firstKeptEntryId", "tokensBefore"} {
		if field, ok := source[key]; ok {
			value[key] = field
		}
	}
	var stored map[string]json.RawMessage
	if len(entry) > 0 {
		if err := json.Unmarshal(entry, &stored); err != nil {
			if !json.Valid(entry) {
				return nil, err
			}
			stored = nil
		}
	}
	details := json.RawMessage(nil)
	if stored == nil {
		details = source["details"]
	} else {
		details = stored["details"]
	}
	if len(details) > 0 && string(details) != "null" {
		value["details"] = details
	}
	return json.Marshal(value)
}

// InterruptedCompactionDisclosure is the durable cancelled-run record declared by the supervisor.
type InterruptedCompactionDisclosure struct {
	Row        map[string]any
	DeclaredAt string
}

// InterruptedCompactionDisclosureFromPayload rebuilds the supervisor-declared cancellation row.
func InterruptedCompactionDisclosureFromPayload(payload json.RawMessage) (*InterruptedCompactionDisclosure, error) {
	var outer struct {
		Interrupted *struct {
			Reason     string  `json:"reason"`
			DeclaredAt *string `json:"declaredAt"`
		} `json:"interruptedCompaction"`
	}
	if err := json.Unmarshal(payload, &outer); err != nil {
		return nil, err
	}
	if outer.Interrupted == nil {
		return nil, nil
	}
	reason := outer.Interrupted.Reason
	if reason != string(CompactionThreshold) && reason != string(CompactionOverflow) && reason != string(CompactionRequested) {
		return nil, nil
	}
	declared := NowISO()
	if outer.Interrupted.DeclaredAt != nil {
		declared = *outer.Interrupted.DeclaredAt
	}
	return &InterruptedCompactionDisclosure{Row: map[string]any{"customType": "compaction_outcome", "content": "Compaction cancelled", "display": true, "details": map[string]any{"reason": reason, "outcome": "cancelled"}}, DeclaredAt: declared}, nil
}
