package cli

import (
	"context"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

const overflowRecoveryFailedMessage = "Context overflow recovery failed after one compact-and-retry attempt. Try reducing context or switching to a larger-context model."

type overflowRecovery uint8

const (
	overflowIdle overflowRecovery = iota
	overflowAttempted
	overflowReported
)

type overflowBoundary uint8

const (
	overflowSettledTurn overflowBoundary = iota
	overflowPreTurn
)

type overflowOutcome uint8

const (
	overflowNotApplicable overflowOutcome = iota
	overflowRetryTurn
	overflowFinished
)

func (b *TurnBoundary) reset() { b.recovery = overflowIdle }
func (b *TurnBoundary) requestedAndThresholdArms(ctx context.Context, engine *core.SessionEngine, model types.Model, apiKey *string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	scheduled := engine.TurnBoundary.ScheduledCompaction()
	if scheduled != nil {
		b.emitJSON(compactionStartEvent(string(core.CompactionOutcomeRequested), scheduled.Instructions))
	}
	pending := engine.TurnBoundary.TakeCompaction()
	var instructions *string
	if pending != nil {
		instructions = pending.Instructions
	}
	if pending != nil {
		outcome, err := engine.Session.Compact(instructions, model, apiKey, nil)
		if err != nil {
			b.endUnsuccessfully(engine, core.CompactionOutcomeRequested, core.CompactionOutcomeFailed, "Requested compaction failed: "+err.Error(), instructions)
			return nil
		}
		if outcome.Run != nil {
			if engine.Telemetry != nil {
				engine.Telemetry.NoteCompaction(&outcome.Run.DurationMS)
			}
			engine.Session.MarkCompactAutoRefinePending()
			b.emitIPythonStateRow(*outcome.Run)
			b.emitJSON(compactionEndSuccessEvent(string(core.CompactionOutcomeRequested), *outcome.Run, false, instructions))
			return nil
		}
		b.endUnsuccessfully(engine, core.CompactionOutcomeRequested, core.CompactionOutcomeSkipped, "Requested compaction skipped: "+outcome.Skipped, instructions)
		return nil
	}
	if !engine.Session.AutoCompactionDue(model) {
		return nil
	}
	b.emitJSON(compactionStartEvent(string(core.CompactionOutcomeThreshold), nil))
	outcome, err := engine.Session.Compact(nil, model, apiKey, nil)
	if err != nil {
		b.endUnsuccessfully(engine, core.CompactionOutcomeThreshold, core.CompactionOutcomeFailed, "Auto-compaction failed: "+err.Error(), nil)
		return nil
	}
	if outcome.Run != nil {
		if engine.Telemetry != nil {
			engine.Telemetry.NoteCompaction(&outcome.Run.DurationMS)
		}
		engine.Session.MarkCompactAutoRefinePending()
		b.emitIPythonStateRow(*outcome.Run)
		b.emitJSON(compactionEndSuccessEvent(string(core.CompactionOutcomeThreshold), *outcome.Run, false, nil))
		return nil
	}
	b.endUnsuccessfully(engine, core.CompactionOutcomeThreshold, core.CompactionOutcomeSkipped, "Auto-compaction skipped: "+outcome.Skipped, nil)
	return nil
}
func (b *TurnBoundary) overflowRecoveryAttempt(ctx context.Context, engine *core.SessionEngine, model types.Model, apiKey *string, boundary overflowBoundary) (overflowOutcome, error) {
	last := engine.Session.LastAssistantMessage()
	if last == nil || last.Standard == nil || last.Standard.Assistant == nil {
		return overflowNotApplicable, nil
	}
	wire := last.Standard.Assistant
	if wire.StopReason != agent.StopReasonError {
		b.reset()
		return overflowNotApplicable, nil
	}
	if wire.Provider != model.Provider || wire.Model != model.ID {
		return overflowNotApplicable, nil
	}
	if timestamp, ok := engine.Session.LatestCompactionTimestamp(); ok && wire.Timestamp >= 0 && uint64(wire.Timestamp) <= timestamp {
		return overflowNotApplicable, nil
	}
	pending := engine.TurnBoundary.CompactionScheduled()
	if !engine.Session.Compaction.Enabled && !pending {
		return overflowNotApplicable, nil
	}
	if !core.IsContextOverflowFailure(wire, model.ContextWindow) {
		return overflowNotApplicable, nil
	}
	switch b.recovery {
	case overflowAttempted:
		b.recovery = overflowReported
		b.endUnsuccessfully(engine, core.CompactionOutcomeOverflow, core.CompactionOutcomeFailed, overflowRecoveryFailedMessage, nil)
		return overflowFinished, nil
	case overflowReported:
		return overflowNotApplicable, nil
	case overflowIdle:
		b.recovery = overflowAttempted
	}
	engine.Session.DropTrailingAssistant(core.TrailingAssistantAny)
	var instructions *string
	if request := engine.TurnBoundary.TakeCompaction(); request != nil {
		instructions = request.Instructions
	}
	b.emitJSON(compactionStartEvent(string(core.CompactionOutcomeOverflow), instructions))
	outcome, err := engine.Session.Compact(instructions, model, apiKey, nil)
	if err != nil {
		b.endUnsuccessfully(engine, core.CompactionOutcomeOverflow, core.CompactionOutcomeFailed, "Context overflow recovery failed: "+err.Error(), instructions)
		return overflowFinished, nil
	}
	if outcome.Run == nil {
		b.endUnsuccessfully(engine, core.CompactionOutcomeOverflow, core.CompactionOutcomeSkipped, "Auto-compaction skipped: "+outcome.Skipped, instructions)
		return overflowFinished, nil
	}
	run := *outcome.Run
	if engine.Telemetry != nil {
		engine.Telemetry.NoteCompaction(&run.DurationMS)
	}
	engine.Session.MarkCompactAutoRefinePending()
	b.emitIPythonStateRow(run)
	b.emitJSON(compactionEndSuccessEvent(string(core.CompactionOutcomeOverflow), run, true, instructions))
	engine.Session.DropTrailingAssistant(core.TrailingAssistantErrorOnly)
	if boundary == overflowPreTurn {
		return overflowFinished, nil
	}
	if err := engine.Session.Agent.ContinueRun(ctx); err != nil {
		return overflowFinished, err
	}
	if err := engine.Session.Agent.WaitForIdle(ctx); err != nil {
		return overflowFinished, err
	}
	return overflowRetryTurn, nil
}
