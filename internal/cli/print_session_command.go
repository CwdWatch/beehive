package cli

import (
	"strings"

	"github.com/csmoke66/beehive/internal/core"
)

// compactCustomInstructions returns non-empty trimmed /compact arguments.
func compactCustomInstructions(command core.SessionSlashCommand) *string {
	args := strings.TrimSpace(command.Args)
	if args == "" {
		return nil
	}
	return &args
}

// manualCompactionEndSuccessEvent maps a completed manual compaction to the print wire shape.
func manualCompactionEndSuccessEvent(run core.CompactRun, instructions *string) map[string]any {
	event := compactionEndSuccessEvent("manual", run, false, instructions)
	return event
}

// manualCompactionEndUnsuccessfulEvent maps a manual compaction skip or failure to the print wire shape.
func manualCompactionEndUnsuccessfulEvent(message, severity string, instructions *string) map[string]any {
	event := map[string]any{"type": "compaction_end", "reason": "manual", "aborted": false, "willRetry": false, "errorMessage": message, "errorSeverity": severity}
	if instructions != nil {
		event["customInstructions"] = *instructions
	}
	return event
}
