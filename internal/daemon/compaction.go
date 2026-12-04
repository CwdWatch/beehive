package daemon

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
