package daemon

import (
	"context"
	"encoding/json"
	"log"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
)

type promptCompactionKey struct{}

func promptCompactionBoundary(ctx context.Context, turn agent.ShouldStopAfterTurnContext) (bool, error) {
	if check, ok := ctx.Value(promptCompactionKey{}).(agent.ShouldStopAfterTurnFn); ok {
		return check(ctx, turn)
	}
	return false, nil
}

// AutoCompactionRun records whether a threshold check ran or committed a summary.
type AutoCompactionRun uint8

const (
	AutoCompactionNotDue AutoCompactionRun = iota
	AutoCompactionRan
	AutoCompactionCompacted
	AutoCompactionCancelled
)

// ContinuesThresholdChecks determines whether another threshold check is allowed.
// A failed or skipped attempt suppresses subsequent checks for this turn.
func (r AutoCompactionRun) ContinuesThresholdChecks() bool { return r != AutoCompactionRan }

// RunAutoCompaction checks the session policy and emits events when it requests compaction.
func (e *AgentSessionEngine) RunAutoCompaction(ctx context.Context, route *core.ResolvedImageModel, emit func(EngineEvent) bool) AutoCompactionRun {
	if !e.autoCompactionEnabled.Load() {
		return AutoCompactionNotDue
	}
	model, err := e.SessionModel()
	if err != nil {
		return AutoCompactionNotDue
	}
	handles := e.BuiltHandles()
	if handles == nil || handles.Session == nil || handles.Session.Session == nil || handles.TurnAgent == nil {
		return AutoCompactionNotDue
	}
	live := handles.Session.Session
	defer emitPluginFailureNotices(live.Plugins, emit)
	thresholdModel := model
	if route != nil {
		thresholdModel = route.Model
	}
	if !live.AutoCompactionDue(thresholdModel) {
		return AutoCompactionNotDue
	}
	return e.runDueAutoCompaction(ctx, emit)
}

func (e *AgentSessionEngine) runDueAutoCompaction(ctx context.Context, emit func(EngineEvent) bool) AutoCompactionRun {
	handles := e.BuiltHandles()
	if handles == nil {
		return AutoCompactionNotDue
	}
	start, err := EngineEventValue("compaction_start", CompactionStartEvent("threshold", nil))
	if err != nil || (emit != nil && !emit(start)) {
		return AutoCompactionCancelled
	}
	compactCtx, cancel := context.WithCancel(ctx)
	controller := e.SetAutoCompactionAbort(cancel)
	defer func() {
		e.clearAutoCompactionAbort(controller)
		cancel()
	}()
	outcome, runErr := e.RunCompaction(compactCtx, CompactionRequest{})
	if runErr != nil {
		outcome = CompactionOutcome{Kind: "failed", Error: runErr.Error()}
	}
	if outcome.Kind == "compacted" && outcome.Run != nil {
		if len(outcome.Run.IpythonState) > 0 {
			var notice any
			if err := json.Unmarshal(outcome.Run.IpythonState, &notice); err != nil {
				return AutoCompactionRan
			}
			event, err := EngineEventValue("custom_message", map[string]any{"message": notice})
			if err != nil || (emit != nil && !emit(event)) {
				return AutoCompactionCancelled
			}
		}
		if session := handles.AutonomousBoundary.Session; session != nil && session.Telemetry != nil {
			duration := outcome.Run.DurationMS
			session.Telemetry.NoteCompaction(&duration)
		}
		result, err := CompactionResultValue(outcome.Run.Result, outcome.Run.Entry)
		if err != nil {
			return AutoCompactionRan
		}
		var resultValue, entryValue any
		if err := json.Unmarshal(result, &resultValue); err != nil {
			return AutoCompactionRan
		}
		if err := json.Unmarshal(outcome.Run.Entry, &entryValue); err != nil {
			return AutoCompactionRan
		}
		compaction := map[string]any{"entry": entryValue, "event": CompactionEndSuccess("threshold", resultValue, false, nil)}
		end, err := EngineEventValue("compaction", compaction)
		if err != nil || (emit != nil && !emit(end)) {
			return AutoCompactionCancelled
		}
		return AutoCompactionCompacted
	}
	kind := CompactionFailed
	message := "Auto-compaction failed: " + outcome.Error
	if outcome.Kind == "skipped" {
		kind = CompactionSkipped
		message = "Auto-compaction skipped: " + outcome.Message
	}
	if outcome.Kind == "aborted" {
		kind = CompactionCancelled
		message = "Compaction cancelled"
	}
	if !e.emitUnsuccessfulCompaction(CompactionThreshold, kind, message, nil, emit) {
		return AutoCompactionCancelled
	}
	return AutoCompactionRan

}

func emitPluginFailureNotices(plugins *core.SessionPlugins, emit func(EngineEvent) bool) {
	if plugins == nil || emit == nil {
		return
	}
	for _, failure := range plugins.TakeFailureNotices() {
		row := map[string]any{"role": "custom", "customType": "plugin_failure", "content": failure, "display": true, "timestamp": core.NowMillis()}
		event, err := EngineEventValue("custom_message", map[string]any{"message": row})
		if err != nil {
			log.Printf("beehive: plugin failure notice encoding failed: %v", err)
			continue
		}
		if !emit(event) {
			log.Printf("beehive: plugin failure notice delivery rejected: %s", failure)
		}
	}
}
