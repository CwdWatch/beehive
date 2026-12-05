package daemon

import "encoding/json"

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

// CompactionResultValue builds the client-facing result and includes stored details when present.
func CompactionResultValue(result, entry json.RawMessage) (json.RawMessage, error) {
	var value map[string]json.RawMessage
	if err := json.Unmarshal(result, &value); err != nil {
		return nil, err
	}
	var stored struct {
		Details json.RawMessage `json:"details"`
	}
	if err := json.Unmarshal(entry, &stored); err != nil {
		return nil, err
	}
	if len(stored.Details) > 0 && string(stored.Details) != "null" {
		value["details"] = stored.Details
	}
	return json.Marshal(value)
}
