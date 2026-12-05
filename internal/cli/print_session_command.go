package cli

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func compactCustomInstructions(command core.SessionSlashCommand) *string {
	args := strings.TrimSpace(command.Args)
	if args == "" {
		return nil
	}
	return &args
}

func manualCompactionEndSuccessEvent(run core.CompactionExecution, instructions *string) map[string]any {
	details := run.Entry.Details
	if len(details) == 0 {
		details = json.RawMessage(`{"readFiles":[],"modifiedFiles":[]}`)
	}
	event := map[string]any{"type": "compaction_end", "reason": "manual", "result": map[string]any{"summary": run.Result.Summary, "firstKeptEntryId": run.Result.FirstKeptEntryID, "tokensBefore": run.Result.TokensBefore, "details": details}, "aborted": false, "willRetry": false}
	if instructions != nil {
		event["customInstructions"] = *instructions
	}
	return event
}

func manualCompactionEndUnsuccessfulEvent(message, severity string, instructions *string) map[string]any {
	event := map[string]any{"type": "compaction_end", "reason": "manual", "aborted": false, "willRetry": false, "errorMessage": message, "errorSeverity": severity}
	if instructions != nil {
		event["customInstructions"] = *instructions
	}
	return event
}

func executePromptSessionCommand(ctx context.Context, engine *core.SessionEngine, goal *PrintGoalSurface, model types.Model, apiKey *string, autonomous *core.AutonomousRuntimeState, boundary *TurnBoundary, command core.SessionSlashCommand, images []agent.ImageContent) core.SessionCommandExecution {
	goal.EmitCommandPhase("preparing", command.Text)
	goal.EmitCommandPhase("running", command.Text)
	goal.EmitRowPair(sessionCommandEchoForPrint(command))
	isCompact := command.Name == "compact"
	instructions := compactCustomInstructions(command)
	if isCompact {
		goal.EmitStreamEvent(compactionStartEvent("manual", instructions))
	}
	execution, err := engine.ExecuteSessionCommand(ctx, core.SessionCommandParams{Model: model, APIKey: apiKey, Autonomous: autonomous}, command, images)
	if err != nil {
		message := err.Error()
		execution.Error = &message
	}
	if isCompact {
		if execution.Compaction != nil {
			if execution.Compaction.IPythonState != nil {
				goal.EmitRowPair(*execution.Compaction.IPythonState)
			}
			goal.EmitStreamEvent(manualCompactionEndSuccessEvent(*execution.Compaction, instructions))
		} else if execution.CompactionSkipped != nil {
			goal.EmitStreamEvent(manualCompactionEndUnsuccessfulEvent(*execution.CompactionSkipped, "warning", instructions))
		} else {
			message := "compaction did not run"
			if execution.Error != nil {
				message = *execution.Error
			}
			goal.EmitStreamEvent(manualCompactionEndUnsuccessfulEvent("Compaction failed: "+message, "error", instructions))
		}
	}
	if pending := execution.PendingRefinement; pending != nil {
		boundary.reportBackgroundRefinement(func() (*core.RefinementResult, error) {
			result := <-pending
			if result.Err != nil {
				return nil, result.Err
			}
			return &result.Value.Result, nil
		}, true)
	}
	if command.Name == "goal" {
		goal.PublishGoalForced(engine)
	}
	if execution.ContinuationMessage != nil {
		goal.EmitCommandQueueHold(command.Text, execution.ContinuationMessage)
	}
	if len(execution.Messages) > 1 {
		for _, row := range execution.Messages[1:] {
			goal.EmitRowPair(row)
		}
	}
	if execution.ContinuationMessage != nil {
		goal.EmitCommandQueueDrain(execution.ContinuationMessage)
	} else {
		goal.EmitQueueIdle()
	}
	return execution
}

func sessionCommandEchoForPrint(command core.SessionSlashCommand) types.CustomMessage {
	details, _ := json.Marshal(map[string]any{"command": map[string]any{"name": command.Name, "args": command.Args, "text": command.Text}})
	return types.CustomMessage{CustomType: "session_slash_command", Content: types.UserContent{Text: command.Text}, Display: true, Details: details, Timestamp: core.NowMillis(), Rest: types.NewOrderedObject()}
}
