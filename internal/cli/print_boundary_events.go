package cli

import (
	"encoding/json"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func compactionStartEvent(reason string, instructions *string) map[string]any {
	event := map[string]any{"type": "compaction_start", "reason": reason}
	if instructions != nil {
		event["customInstructions"] = *instructions
	}
	return event
}
func compactionEndSuccessEvent(reason string, run core.CompactRun, willRetry bool, instructions *string) map[string]any {
	details := json.RawMessage(run.Entry.Details)
	if len(details) == 0 {
		details = json.RawMessage(`{"readFiles":[],"modifiedFiles":[]}`)
	}
	event := map[string]any{"type": "compaction_end", "reason": reason, "result": map[string]any{"summary": run.Result.Summary, "firstKeptEntryId": run.Result.FirstKeptEntryID, "tokensBefore": run.Result.TokensBefore, "details": details}, "aborted": false, "willRetry": willRetry}
	if instructions != nil {
		event["customInstructions"] = *instructions
	}
	return event
}
func (b *TurnBoundary) emitIPythonStateRow(run core.CompactRun) {
	if !b.jsonMode || run.IPythonState == nil {
		return
	}
	value := customRowWireValue(*run.IPythonState)
	b.emitMessagePair(value)
}
func (b *TurnBoundary) emitMessagePair(message json.RawMessage) {
	b.emitJSON(map[string]any{"type": "message_start", "message": message})
	b.emitJSON(map[string]any{"type": "message_end", "message": message})
}
func (b *TurnBoundary) endUnsuccessfully(engine *core.SessionEngine, reason core.CompactionOutcomeReason, outcome core.CompactionOutcomeKind, message string, instructions *string) {
	row, err := engine.Session.RecordCompactionOutcome(reason, outcome, message)
	if err != nil {
		b.emitJSON(map[string]any{"type": "error", "message": err.Error()})
	} else if b.jsonMode {
		b.emitMessagePair(customRowWireValue(row))
	}
	event := map[string]any{"type": "compaction_end", "reason": string(reason), "aborted": false, "willRetry": false, "errorMessage": message}
	if outcome == core.CompactionOutcomeSkipped {
		event["errorSeverity"] = "warning"
	}
	if instructions != nil {
		event["customInstructions"] = *instructions
	}
	b.emitJSON(event)
}
func (b *TurnBoundary) emitJSON(event map[string]any) {
	if b.jsonMode && b.sink != nil {
		b.sink(event)
	}
}
func customRowWireValue(row types.CustomMessage) json.RawMessage {
	raw, err := json.Marshal(struct {
		Type   string              `json:"type"`
		Custom types.CustomMessage `json:"custom"`
	}{"custom", row})
	if err != nil {
		return json.RawMessage("null")
	}
	return raw
}
