package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

const OverflowRecoveryFailedMessage = "Context overflow recovery failed after one compact-and-retry attempt. Try reducing context or switching to a larger-context model."

type OverflowRecoveryState uint8

const (
	OverflowIdle OverflowRecoveryState = iota
	OverflowAttempted
	OverflowReported
)

type OverflowArmRun uint8

const (
	OverflowNotApplicable OverflowArmRun = iota
	OverflowRetryTurn
	OverflowFinished
	OverflowCancelled
)

// OverflowGuards reports whether assistant is a recoverable overflow from the
// currently routed model and after the latest compaction boundary. A pending
// scheduled compaction enables recovery even when automatic compaction is off.
func OverflowGuards(assistant *agent.AssistantMessage, runModel types.Model, latestCompactionTimestamp *uint64, compactionEnabled, compactionScheduled bool) bool {
	if assistant == nil || (!compactionEnabled && !compactionScheduled) {
		return false
	}
	if assistant.Provider != runModel.Provider || assistant.Model != runModel.ID {
		return false
	}
	if latestCompactionTimestamp != nil && assistant.Timestamp >= 0 && uint64(assistant.Timestamp) <= *latestCompactionTimestamp {
		return false
	}
	return core.IsContextOverflowFailure(assistant, runModel.ContextWindow)
}

// OverflowRecoveryGuard enforces one compaction retry per overflowing turn.
type OverflowRecoveryGuard struct {
	mu    sync.Mutex
	state OverflowRecoveryState
}

// Reset starts a fresh recovery episode after a new prompt or settled success.
func (g *OverflowRecoveryGuard) Reset() { g.mu.Lock(); g.state = OverflowIdle; g.mu.Unlock() }

// Begin claims the single retry, reports its second overflow once, and ignores later ones.
func (g *OverflowRecoveryGuard) Begin(isOverflow bool) OverflowArmRun {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !isOverflow {
		return OverflowNotApplicable
	}
	switch g.state {
	case OverflowIdle:
		g.state = OverflowAttempted
		return OverflowRetryTurn
	case OverflowAttempted:
		g.state = OverflowReported
		return OverflowFinished
	case OverflowReported:
		return OverflowNotApplicable
	}
	return OverflowNotApplicable
}

// Finish marks an unsuccessful recovery as reported, deduplicating later notices.
func (g *OverflowRecoveryGuard) Finish() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.state == OverflowReported {
		return false
	}
	g.state = OverflowReported
	return true
}

// State returns the current recovery state.
func (g *OverflowRecoveryGuard) State() OverflowRecoveryState {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.state
}

func (e *AgentSessionEngine) resetOverflowRecovery() {
	e.overflowRecovery.Reset()
}

func (e *AgentSessionEngine) lastLoopAssistantMessage() *agent.AssistantMessage {
	handles := e.BuiltHandles()
	if handles == nil || handles.AutonomousBoundary.Session == nil {
		return nil
	}
	return handles.AutonomousBoundary.Session.LatestSettledAssistant()
}

func (e *AgentSessionEngine) runPreTurnOverflowCompaction(ctx context.Context, emit func(EngineEvent) bool) bool {
	assistant := e.lastLoopAssistantMessage()
	switch e.overflowRecoveryAttempt(ctx, assistant, emit, nil) {
	case OverflowRetryTurn, OverflowFinished, OverflowNotApplicable:
		return true
	case OverflowCancelled:
		return false
	}
	return false
}

func (e *AgentSessionEngine) overflowRecoveryAttempt(ctx context.Context, assistant *agent.AssistantMessage, emit func(EngineEvent) bool, route *core.ResolvedImageModel) OverflowArmRun {
	if assistant == nil {
		return OverflowNotApplicable
	}
	handles := e.BuiltHandles()
	if handles == nil || handles.Session == nil || handles.Session.Session == nil || handles.TurnAgent == nil {
		return OverflowNotApplicable
	}
	var model types.Model
	if route != nil {
		model = route.Model
	} else {
		var err error
		model, err = e.SessionModel()
		if err != nil {
			return OverflowNotApplicable
		}
		loopModel := handles.TurnAgent.State().Model
		if loopModel.Provider != "" && loopModel.ID != "" {
			model.ID = loopModel.ID
			model.Name = loopModel.Name
			model.Api = loopModel.API
			model.Provider = loopModel.Provider
			model.BaseURL = loopModel.BaseURL
			model.Reasoning = loopModel.Reasoning
			model.ContextWindow = loopModel.ContextWindow
			model.MaxTokens = loopModel.MaxTokens
			model.MaxTokensExplicit = loopModel.MaxTokensExplicit
		}
	}
	live := handles.Session.Session
	var latest *uint64
	if timestamp, ok := live.LatestCompactionTimestamp(); ok {
		latest = &timestamp
	}
	boundary := handles.AutonomousBoundary.TurnBoundary
	scheduled := boundary != nil && boundary.CompactionScheduled()
	if !OverflowGuards(assistant, model, latest, e.autoCompactionEnabled.Load(), scheduled) {
		return OverflowNotApplicable
	}
	arm := e.overflowRecovery.Begin(true)
	if arm == OverflowFinished {
		if !e.emitUnsuccessfulCompaction(CompactionOverflow, CompactionFailed, OverflowRecoveryFailedMessage, nil, emit) {
			return OverflowCancelled
		}
		return OverflowFinished
	}
	if arm != OverflowRetryTurn {
		return arm
	}
	DropTrailingAssistant(handles.TurnAgent)
	var instructions *string
	if boundary != nil {
		if pending := boundary.TakeCompaction(); pending != nil {
			instructions = pending.Instructions
		}
	}
	start, err := EngineEventValue("compaction_start", CompactionStartEvent("overflow", instructions))
	if err != nil || emit != nil && !emit(start) {
		e.overflowRecovery.Finish()
		return OverflowCancelled
	}
	model, apiKey := e.ResolveRequestTarget(model)
	compactCtx, cancel := context.WithCancel(ctx)
	controller := e.SetAutoCompactionAbort(cancel)
	outcome, runErr := e.RunCompaction(compactCtx, CompactionRequest{CustomInstructions: instructions, Model: &model, APIKey: apiKey})
	e.clearAutoCompactionAbort(controller)
	cancel()
	if runErr != nil {
		outcome = CompactionOutcome{Kind: "failed", Error: runErr.Error()}
	}
	if outcome.Kind == "compacted" && outcome.Run != nil {
		return e.finishOverflowCompaction(outcome.Run, instructions, emit)
	}
	kind, message := CompactionFailed, "Context overflow recovery failed: "+outcome.Error
	if outcome.Kind == "skipped" {
		kind, message = CompactionSkipped, "Auto-compaction skipped: "+outcome.Message
	}
	if outcome.Kind == "aborted" {
		kind, message = CompactionCancelled, "Compaction cancelled"
	}
	e.overflowRecovery.Finish()
	if !e.emitUnsuccessfulCompaction(CompactionOverflow, kind, message, instructions, emit) {
		return OverflowCancelled
	}
	return OverflowFinished
}

func (e *AgentSessionEngine) finishOverflowCompaction(run *CompactionRun, instructions *string, emit func(EngineEvent) bool) OverflowArmRun {
	handles := e.BuiltHandles()
	if handles == nil || handles.Session == nil || handles.Session.Session == nil || handles.TurnAgent == nil {
		e.overflowRecovery.Finish()
		return OverflowFinished
	}
	if session := handles.AutonomousBoundary.Session; session != nil && session.Telemetry != nil {
		duration := run.DurationMS
		session.Telemetry.NoteCompaction(&duration)
	}
	if len(run.IpythonState) > 0 {
		var notice any
		if err := json.Unmarshal(run.IpythonState, &notice); err != nil {
			log.Printf("bh-daemon: overflow compaction IPython state decode failed: %v", err)
		} else {
			event, err := EngineEventValue("custom_message", map[string]any{"message": notice})
			if err != nil || emit != nil && !emit(event) {
				return OverflowCancelled
			}
		}
	}
	result, err := CompactionResultValue(run.Result, run.Entry)
	if err != nil {
		e.overflowRecovery.Finish()
		return OverflowFinished
	}
	var resultValue, entryValue any
	if json.Unmarshal(result, &resultValue) != nil || json.Unmarshal(run.Entry, &entryValue) != nil {
		e.overflowRecovery.Finish()
		return OverflowFinished
	}
	end, err := EngineEventValue("compaction", map[string]any{"entry": entryValue, "event": CompactionEndSuccess("overflow", resultValue, true, instructions)})
	if err != nil || emit != nil && !emit(end) {
		return OverflowCancelled
	}
	DropTrailingAssistant(handles.TurnAgent)
	return OverflowRetryTurn
}

func (e *AgentSessionEngine) finishGoalForTerminalError(assistant *agent.AssistantMessage) {
	if assistant == nil || assistant.StopReason != agent.StopReasonError || e.IsQuotaParked(time.Now()) {
		return
	}
	handles := e.BuiltHandles()
	if handles == nil || handles.AutonomousBoundary.Session == nil {
		return
	}
	var failureKind *string
	if kind := core.ProviderStreamFailureKind(assistant); kind != "" {
		failureKind = &kind
	}
	if err := handles.AutonomousBoundary.Session.FailGoalForTerminalError(assistant.ErrorMessage, failureKind); err != nil {
		log.Printf("bh-daemon: goal terminal finish persist failed: %v", err)
	}
	if wakeAt := handles.AutonomousBoundary.Session.GoalBackoffWakeAt(); wakeAt != nil {
		if _, ok := e.ScheduleGoalBackoffWake(*wakeAt); !ok {
			log.Printf("bh-daemon: could not schedule failed goal turn wake")
		}
	} else {
		e.CancelGoalBackoffWake()
	}
}

// RunPromptWithOverflow adds the one-compaction retry to the production prompt path.
func (e *AgentSessionEngine) RunPromptWithOverflow(ctx context.Context, request PromptRequest, emit func(EngineEvent) bool) error {
	return e.runPromptEpisode(ctx, request, emit, e.armPluginTurnRoute)
}

func (e *AgentSessionEngine) runPromptEpisode(ctx context.Context, request PromptRequest, emit func(EngineEvent) bool, resolve pluginTurnRouteResolver) error {
	episode := promptEpisode{resolve: resolve}
	if e.operations != nil {
		e.operations.mu.RLock()
		customRun := e.operations.runPrompt
		e.operations.mu.RUnlock()
		if customRun != nil {
			return e.runPromptInner(ctx, FreshPrompt, request, emit, &episode)
		}
	}
	e.resetOverflowRecovery()
	if !e.runPreTurnOverflowCompaction(ctx, emit) {
		if err := ctx.Err(); err != nil {
			return err
		}
		return errors.New(OverflowRecoveryFailedMessage)
	}
	var promptErr error
	admission := FreshPrompt
	for {
		promptErr = e.runPromptInner(ctx, admission, request, emit, &episode)
		if ctx.Err() != nil {
			return promptErr
		}
		assistant := e.lastLoopAssistantMessage()
		if assistant == nil || assistant.StopReason != agent.StopReasonError {
			e.resetOverflowRecovery()
			return promptErr
		}
		switch e.overflowRecoveryAttempt(ctx, assistant, emit, episode.route) {
		case OverflowRetryTurn:
			admission = ContinueTurn
			continue
		case OverflowCancelled:
			if err := ctx.Err(); err != nil {
				return err
			}
			return promptErr
		case OverflowFinished, OverflowNotApplicable:
			e.finishGoalForTerminalError(assistant)
			return promptErr
		}
	}
}
