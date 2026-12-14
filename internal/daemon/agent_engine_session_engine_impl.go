package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// AgentEngineSessionImpl binds turn and compaction operations for one live session.
type AgentEngineSessionImpl struct {
	mu                         sync.RWMutex
	runPrompt                  func(context.Context, PromptRequest, func(EngineEvent) bool) error
	runCompaction              func(context.Context, CompactionRequest) (CompactionOutcome, error)
	runSideQuestion            func(context.Context, SideQuestionRequest, func(string) bool) (string, error)
	abort                      context.CancelFunc
	steeringMode, followUpMode string
}

// Bind installs the concrete core-session operations atomically.
func (e *AgentEngineSessionImpl) Bind(prompt func(context.Context, PromptRequest, func(EngineEvent) bool) error, compact func(context.Context, CompactionRequest) (CompactionOutcome, error), side func(context.Context, SideQuestionRequest, func(string) bool) (string, error), abort context.CancelFunc) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.runPrompt = prompt
	e.runCompaction = compact
	e.runSideQuestion = side
	e.abort = abort
}

// RunPrompt dispatches to the live turn runner.
func (e *AgentEngineSessionImpl) RunPrompt(ctx context.Context, request PromptRequest, emit func(EngineEvent) bool) error {
	e.mu.RLock()
	run := e.runPrompt
	e.mu.RUnlock()
	if run == nil {
		return errors.New("session turn runner is not bound")
	}
	return run(ctx, request, emit)
}

// RunCompaction dispatches the session-owned compaction operation.
func (e *AgentEngineSessionImpl) RunCompaction(ctx context.Context, request CompactionRequest) (CompactionOutcome, error) {
	e.mu.RLock()
	run := e.runCompaction
	e.mu.RUnlock()
	if run == nil {
		return CompactionOutcome{}, errors.New("session compaction runner is not bound")
	}
	return run(ctx, request)
}

// RunSideQuestion runs a detached question turn.
func (e *AgentEngineSessionImpl) RunSideQuestion(ctx context.Context, request SideQuestionRequest, emit func(string) bool) (string, error) {
	e.mu.RLock()
	run := e.runSideQuestion
	e.mu.RUnlock()
	if run == nil {
		return "", errors.New("session side-question runner is not bound")
	}
	return run(ctx, request, emit)
}

// AbortInFlightTurn cancels the current provider operation if one is bound.
func (e *AgentEngineSessionImpl) AbortInFlightTurn() {
	e.mu.RLock()
	abort := e.abort
	e.mu.RUnlock()
	if abort != nil {
		abort()
	}
}

// SetQueueModes applies steering/follow-up delivery modes live.
func (e *AgentEngineSessionImpl) SetQueueModes(steering, followUp string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.steeringMode = steering
	e.followUpMode = followUp
}

var _ SessionEngine = (*AgentEngineSessionImpl)(nil)

// BindSessionOperations installs the core session's turn and side-runner functions.
func (e *AgentSessionEngine) BindSessionOperations(prompt func(context.Context, PromptRequest, func(EngineEvent) bool) error, compact func(context.Context, CompactionRequest) (CompactionOutcome, error), side func(context.Context, SideQuestionRequest, func(string) bool) (string, error), abort context.CancelFunc) {
	if e.operations == nil {
		e.operations = &AgentEngineSessionImpl{}
	}
	e.operations.Bind(prompt, compact, side, abort)
}

func decodeInjectedPromptMessage(raw json.RawMessage) (*core.CustomMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	custom := new(core.CustomMessage)
	if err := json.Unmarshal(raw, custom); err != nil {
		return nil, err
	}
	if timestamp, ok := fields["timestamp"]; ok {
		if string(timestamp) == "null" {
			return nil, errors.New("injected prompt timestamp cannot be null")
		}
	} else {
		custom.Timestamp = uint64(max(time.Now().UnixMilli(), 0))
	}
	return custom, nil
}

// RunPrompt applies overflow recovery around a normal model turn.
func (e *AgentSessionEngine) RunPrompt(ctx context.Context, request PromptRequest, emit func(EngineEvent) bool) error {
	return e.RunPromptWithOverflow(ctx, request, emit)
}

// runPromptInner forwards one model turn to the bound core session.
func (e *AgentSessionEngine) runPromptInner(ctx context.Context, admission TurnAdmission, request PromptRequest, emit func(EngineEvent) bool, episode *promptEpisode) (result error) {
	goalAdmission := e.captureGoalAdmission()
	if admission == FreshPrompt && !request.SkipPromptTemplates {
		if strings.HasPrefix(request.Message, "/skill:") {
			request.Message = e.ExpandSkillSubmission(ctx, request.Message)
		}
		for i := range request.Batch {
			if strings.HasPrefix(request.Batch[i].Text, "/skill:") {
				request.Batch[i].Text = e.ExpandSkillSubmission(ctx, request.Batch[i].Text)
			}
		}
	}
	if e.operations != nil {
		e.operations.mu.RLock()
		run := e.operations.runPrompt
		e.operations.mu.RUnlock()
		if run != nil {
			return run(ctx, request, emit)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	model, err := e.ResolveModel()
	if err != nil {
		return err
	}
	preTurnReady := e.LiveHandles() != nil
	if err := e.EnsureCoreSessionAsync(ctx, model); err != nil {
		return err
	}
	handles := e.BuiltHandles()
	if handles == nil || handles.Session == nil || handles.Session.Session == nil || handles.TurnAgent == nil {
		return errors.New("session not built")
	}
	defer func() { result = errors.Join(result, handles.Session.FlushDeferredGoalRollbacks()) }()
	live := handles.Session.Session
	for i, row := range request.ParkedRows {
		if len(row) == 0 {
			continue
		}
		var message agent.AgentMessage
		if err := json.Unmarshal(row, &message); err != nil {
			return err
		}
		if message.Role != "custom" {
			return errors.New("parked row is not a custom message")
		}
		event, err := EngineEventValue("custom_message", map[string]any{"message": json.RawMessage(row)})
		if err != nil {
			return err
		}
		if emit != nil && !emit(event) {
			return context.Canceled
		}
		handles.TurnAgent.AppendMessages([]agent.AgentMessage{message})
		request.ParkedRows[i] = nil
	}
	defer emitPluginFailureNotices(live.Plugins, emit)
	if admission == FreshPrompt && len(request.CustomMessage) == 0 && len(request.Batch) == 0 {
		command := live.ClassifySessionCommand(request.Message)
		if command != nil && command.Name == "goal" {
			images := make([]agent.ImageContent, 0, len(request.Images))
			for _, raw := range request.Images {
				var image agent.ImageContent
				if err := json.Unmarshal(raw, &image); err != nil {
					return err
				}
				images = append(images, image)
			}
			continuation, err := executeWorkerGoalCommand(ctx, handles.Session, *command, images, emit)
			if err != nil {
				return err
			}
			if emit != nil && !e.GoalUpdateIfChanged(emit, true) {
				return context.Canceled
			}
			if continuation == nil {
				return nil
			}
			request.CustomMessage, err = json.Marshal(continuation)
			if err != nil {
				return err
			}
			request.Message = ""
			request.Images = nil
		}
	}
	effectiveThinking := e.EffectiveThinkingLevel()
	e.serviceTierMu.RLock()
	serviceTier := e.serviceTier
	if serviceTier != nil {
		value := *serviceTier
		serviceTier = &value
	}
	e.serviceTierMu.RUnlock()
	var agentServiceTier *agent.ServiceTier
	if serviceTier != nil {
		value := agent.ServiceTier(*serviceTier)
		agentServiceTier = &value
	}
	var custom *core.CustomMessage
	if admission == FreshPrompt && len(request.CustomMessage) > 0 {
		var err error
		custom, err = decodeInjectedPromptMessage(request.CustomMessage)
		if err != nil {
			return err
		}
	}
	busy := handles.TurnAgent.HasActiveRun()
	if episode.route == nil && !busy {
		carriesImages := CustomMessageCarriesImages(custom)
		var promptTokens uint64
		if custom == nil {
			carriesImages = rawCarriesImage(request.Images) || slices.ContainsFunc(request.Batch, func(row PromptBatchRow) bool { return rawCarriesImage(row.Images) })
			promptTokens = uint64(len(request.Message)) / 4
		}
		if model.Provider == PluginProvider {
			route, resolved, err := episode.resolve(ctx, handles, model, core.RouteTurn{HasImages: carriesImages, EstimatedInputTokens: promptTokens})
			if err != nil {
				return err
			}
			if resolved {
				episode.route = &route
			}
		} else if carriesImages {
			episode.route, err = e.resolveImageEpisodeRoute(model, types.ModelThinkingLevel(effectiveThinking), serviceTier)
			if err != nil {
				return err
			}
		}
	}
	routed := episode.route != nil
	if routed {
		model = episode.route.Model
		effectiveThinking = string(episode.route.ThinkingLevel)
	}
	if !busy {
		if message := e.MissingCredentialMessage(model); message != nil {
			return errors.New(*message)
		}
	}
	encodedModel, err := json.Marshal(model)
	if err != nil {
		return err
	}
	var loopModel agent.Model
	if err := json.Unmarshal(encodedModel, &loopModel); err != nil {
		return err
	}
	if routed {
		ctx = agent.WithTurnModel(ctx, agent.AgentModelOverride{Model: loopModel, ThinkingLevel: agent.ThinkingLevel(effectiveThinking)})
		ctx = core.WithTurnProviderTarget(ctx, core.ProviderTarget{Model: model, ServiceTier: episode.route.ServiceTier})
	} else if !busy {
		handles.TurnAgent.SetModelAndThinkingLevel(loopModel, agent.ThinkingLevel(effectiveThinking))
		handles.TurnAgent.SetServiceTier(agentServiceTier)
	}
	if admission == FreshPrompt && !busy && !e.runPreTurnOverflowCompaction(ctx, emit, episode.route) {
		if err := ctx.Err(); err != nil {
			return err
		}
		return errors.New(OverflowRecoveryFailedMessage)
	}
	var thresholdChecks atomic.Bool
	thresholdChecks.Store(true)
	if preTurnReady && !busy {
		outcome := e.RunAutoCompaction(ctx, episode.route, emit)
		if outcome == AutoCompactionCancelled {
			return context.Canceled
		}
		thresholdChecks.Store(outcome.ContinuesThresholdChecks())
	}
	var behavior *core.StreamingBehavior
	if request.StreamingBehavior != nil {
		switch strings.ToLower(strings.TrimSpace(*request.StreamingBehavior)) {
		case "steer":
			value := core.StreamingSteer
			behavior = &value
		case "followup", "follow_up":
			value := core.StreamingFollowUp
			behavior = &value
		default:
			return fmt.Errorf("unsupported streaming behavior %q", *request.StreamingBehavior)
		}
	}
	images := make([]agent.ImageContent, 0, len(request.Images))
	for _, raw := range request.Images {
		var image agent.ImageContent
		if err := json.Unmarshal(raw, &image); err != nil {
			return err
		}
		images = append(images, image)
	}
	batch := make([]core.PromptBatchRow, 0, len(request.Batch))
	for _, row := range request.Batch {
		rowImages := make([]agent.ImageContent, 0, len(row.Images))
		for _, raw := range row.Images {
			var image agent.ImageContent
			if err := json.Unmarshal(raw, &image); err != nil {
				return err
			}
			rowImages = append(rowImages, image)
		}
		batch = append(batch, core.PromptBatchRow{Text: row.Text, Images: rowImages})
	}
	expandTemplates := !request.SkipPromptTemplates
	options := core.PromptOptions{StreamingBehavior: behavior, ExpandPromptTemplates: &expandTemplates, QueueIfBusy: behavior != nil, Batch: batch}
	seats, releaseSeats := acquireRunOnceSeatState(handles.TurnAgent)
	defer releaseSeats()
	defer seats.enter()()
	var parked, ownsRun atomic.Bool
	var stopped atomic.Bool
	var settledAssistant atomic.Pointer[agent.AssistantMessage]
	var abortedAssistant atomic.Bool
	var terminalErrorAssistant atomic.Bool
	var trackedEmit func(EngineEvent) bool
	if emit != nil {
		trackedEmit = e.GoalTrackingEmit(emit)
	}
	subscription := handles.TurnAgent.Subscribe(func(event agent.AgentEvent, _ agent.AbortSignal) error {
		if !ownsRun.Load() || parked.Load() {
			return nil
		}
		var assistant *agent.AssistantMessage
		if event.Kind == "messageEnd" && event.Message != nil {
			assistant = event.Message.Assistant
			if assistant != nil {
				e.AccountAutonomousMessage(assistant.Usage.Input+assistant.Usage.CacheWrite, assistant.Usage.Output, assistant.StopReason == agent.StopReasonError)
			}
		}
		if ctx.Err() != nil {
			abortedAssistant.Store(true)
			return nil
		}
		var budgetSteer *types.CustomMessage
		if assistant != nil {
			settledAssistant.Store(assistant)
			abortedAssistant.Store(assistant.StopReason == agent.StopReasonAborted)
			terminalErrorAssistant.Store(assistant.StopReason == agent.StopReasonError)
			if assistant.StopReason != agent.StopReasonError && assistant.StopReason != agent.StopReasonAborted {
				if session := handles.AutonomousBoundary.Session; session != nil {
					usage := types.Usage{
						Input:       assistant.Usage.Input,
						Output:      assistant.Usage.Output,
						CacheRead:   assistant.Usage.CacheRead,
						CacheWrite:  assistant.Usage.CacheWrite,
						TotalTokens: assistant.Usage.TotalTokens,
						Cost: types.UsageCost{
							Input:      types.JsNumber(assistant.Usage.Cost.Input),
							Output:     types.JsNumber(assistant.Usage.Cost.Output),
							CacheRead:  types.JsNumber(assistant.Usage.Cost.CacheRead),
							CacheWrite: types.JsNumber(assistant.Usage.Cost.CacheWrite),
							Total:      types.JsNumber(assistant.Usage.Cost.Total),
						},
					}
					outcome, err := session.RecordGoalUsage(fmt.Sprintf("a-%d", assistant.Timestamp), usage)
					if err != nil {
						log.Printf("beehive: failed to record goal usage: %v", err)
					} else if outcome == core.UsageOutcomeBudgetReached {
						budgetSteer = session.GoalBudgetLimitSteer()
					}
				}
			}
		}
		var value EngineEvent
		var ok bool
		var err error
		if event.Kind == "messageEnd" && event.Message != nil {
			kind := ""
			switch {
			case event.Message.Assistant != nil:
				kind = "assistant_message"
			case event.Message.ToolResult != nil:
				kind = "tool_result_message"
			case event.Message.User != nil:
				kind = "user_message"
			case event.Message.RoleName() == "custom" && (event.Message.Payload["customType"] == core.GoalContextCustomType || event.Message.Payload["customType"] == core.AgentMessageCustomType || event.Message.Payload["customType"] == core.HEARTBEAT_PROMPT_CUSTOM_TYPE || event.Message.Payload["customType"] == types.InboxNoticeCustomType):
				kind = "custom_message"
			}
			if kind != "" {
				var message map[string]any
				message, err = sessionWireValue(*event.Message)
				if err == nil {
					value, err = EngineEventValue(kind, map[string]any{"message": message})
					ok = err == nil
				}
			} else {
				value, ok, err = agentEventValue(event)
			}
		} else {
			value, ok, err = agentEventValue(event)
		}
		if err != nil {
			return err
		}
		if ok && trackedEmit != nil && !trackedEmit(value) {
			stopped.Store(true)
			return errors.New("engine event emission stopped")
		}
		if budgetSteer != nil {
			customMessage, err := json.Marshal(budgetSteer)
			if err != nil {
				log.Printf("beehive: failed to encode goal budget steering item: %v", err)
			} else {
				update := goalUpdateForHandles(handles)
				var updatePtr *json.RawMessage
				if len(update) > 0 {
					updatePtr = &update
				}
				if err := e.admitGoal(GoalTurnEndWork{Request: PromptRequest{Source: "user", CustomMessage: customMessage}, GoalUpdate: updatePtr, BudgetLimit: true}, goalAdmission); err != nil {
					return err
				}
			}
		}
		return nil
	})
	defer subscription.Unsubscribe()
	stopAbort := context.AfterFunc(ctx, func() {
		if ownsRun.Load() {
			handles.TurnAgent.Abort()
		}
	})
	defer stopAbort()
	var thresholdYielded atomic.Bool
	promptCtx := context.WithValue(ctx, promptCompactionKey{}, agent.ShouldStopAfterTurnFn(func(_ context.Context, turn agent.ShouldStopAfterTurnContext) (bool, error) {
		if len(turn.ToolResults) == 0 || !thresholdChecks.Load() || !e.autoCompactionEnabled.Load() || handles.TurnAgent.HasQueuedMessages() {
			return false, nil
		}
		if boundary := handles.AutonomousBoundary.TurnBoundary; boundary != nil && (boundary.CompactionScheduled() || boundary.RefinePending()) {
			return false, nil
		}
		thresholdModel, err := e.SessionModel()
		if episode.route != nil {
			thresholdModel, err = episode.route.Model, nil
		}
		if err != nil {
			return false, nil
		}
		state := handles.TurnAgent.State()
		messages := make([]core.SessionAgentMessage, 0, len(turn.Context.Messages))
		for _, message := range turn.Context.Messages {
			if row, ok := core.LoopMessageToSession(message); ok {
				messages = append(messages, row)
			}
		}
		due := live.CheckAutoCompaction(messages, thresholdModel, state.ThinkingLevel)
		thresholdYielded.Store(due)
		return due, nil
	}))
	attempt := func() (*agent.AssistantMessage, error) {
		settledAssistant.Store(nil)
		ownsRun.Store(!handles.TurnAgent.HasActiveRun())
		var outcome core.PromptOutcome
		var err error
		if admission == ContinueTurn {
			err = handles.TurnAgent.ContinueRun(promptCtx)
		} else if custom != nil && behavior != nil {
			outcome, err = live.PromptInjectedMessageWithBehavior(promptCtx, custom, *behavior)
		} else if custom != nil {
			outcome, err = live.PromptInjectedMessage(promptCtx, custom)
		} else {
			outcome, err = live.PromptWithImages(promptCtx, request.Message, images, options)
		}
		if err != nil || outcome.Kind != core.PromptOutcomeQueued {
			if ctx.Err() != nil && ownsRun.Load() {
				handles.TurnAgent.Abort()
				// Keep the owning listener until the canceled run settles its usage.
				_ = handles.TurnAgent.WaitForIdle(context.WithoutCancel(ctx))
			}
			episode.attempted = settledAssistant.Load() != nil
			ownsRun.Store(false)
			return settledAssistant.Load(), err
		}
		ownsRun.Store(false)
		settledAssistant.Store(nil)
		kind, err := drainRunOnceQueuedDelivery(ctx, handles.TurnAgent, seats, &parked, &ownsRun, stopped.Load)
		ownsRun.Store(false)
		if kind != TurnOnceMessage {
			return nil, err
		}
		episode.attempted = settledAssistant.Load() != nil
		return settledAssistant.Load(), err
	}
	settings := core.NewSettingsManager(core.NewFileSettingsStorage(e.config.CWD, e.config.AgentDir))
	retry := settings.GetProviderRetryPolicy()
	firstAttempt := true
	runAttempt := func() (*agent.AssistantMessage, error) {
		if stopped.Load() {
			return nil, context.Canceled
		}
		if !firstAttempt {
			DropTrailingAssistant(handles.TurnAgent)
			admission = ContinueTurn
		}
		firstAttempt = false
		for {
			thresholdYielded.Store(false)
			message, err := attempt()
			if !thresholdYielded.Swap(false) || err != nil || ctx.Err() != nil || stopped.Load() {
				return message, err
			}
			outcome := e.runDueAutoCompaction(ctx, trackedEmit)
			if outcome == AutoCompactionCancelled {
				return nil, context.Canceled
			}
			thresholdChecks.Store(outcome.ContinuesThresholdChecks())
			admission = ContinueTurn
		}
	}
	emitRetry := func(event core.AutoRetryEvent) error {
		if recorder := live.SemanticEdges; recorder != nil {
			switch event.Kind {
			case "start":
				recorder.PrepareTurnRetry()
			case "end":
				recorder.ClearTurnRetry()
			}
		}
		if trackedEmit == nil {
			return nil
		}
		value, err := RetryEventToEngineEvent(event)
		if err != nil {
			return err
		}
		if !trackedEmit(value) {
			return context.Canceled
		}
		return nil
	}
	failover := settings.GetProviderFailoverPolicy()
	var candidates []types.Model
	if failover.Enabled && !routed {
		e.modelRegistryMu.RLock()
		registry := e.modelRegistry
		e.modelRegistryMu.RUnlock()
		candidates = resolveModelTurnCandidates(model, registry, e.modelSelectionPolicy(), nil)
	}
	for {
		var promptErr error
		park := e.QuotaParkCallback(settings.GetProviderParkPolicy())
		if len(candidates) == 0 {
			_, promptErr = core.RunTurnWithAutoRetry(ctx, retry, model.ContextWindow, runAttempt, emitRetry, nil, park, e.recoverRejectedProviderAuth)
		} else {
			retryCtx, cancelRetry := context.WithCancel(ctx)
			defer cancelRetry()
			state := NewFailoverState(FailoverTarget{Provider: model.Provider, Model: model.ID}, nil)
			_, promptErr = e.RunWithProviderFailover(retryCtx, state, retry, failover, candidates, func() (*agent.AssistantMessage, error) {
				message, err := runAttempt()
				if message == nil && err == nil {
					return nil, QueuedDeliveryConsumed{}
				}
				return message, err
			}, func(event core.AutoRetryEvent) {
				if err := emitRetry(event); err != nil {
					stopped.Store(true)
					cancelRetry()
				}
			}, trackedEmit, nil, core.ProviderFailoverHooks{Park: park, AuthRecovery: e.recoverRejectedProviderAuth})
			var queued QueuedDeliveryConsumed
			if errors.As(promptErr, &queued) {
				promptErr = nil
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if stopped.Load() {
			return context.Canceled
		}
		if settledAssistant.Load() != nil && !abortedAssistant.Load() && !terminalErrorAssistant.Load() && !errors.Is(promptErr, context.Canceled) {
			if promptErr == nil {
				e.resumeQuotaParkForPrompt(request.Message)
				boundary := e.RunTurnBoundary(ctx, trackedEmit)
				if boundary.Disposition == BoundaryCancelled {
					return context.Canceled
				}
				if boundary.Disposition == BoundaryStoppedForCompaction {
					message := "Compaction completed. Continue the work using the retained context."
					if !boundary.Compacted {
						message = "Compaction did not complete. Review the reported reason and continue the work."
					}
					custom = &core.CustomMessage{CustomType: "compaction_continuation", Content: types.UserContent{Text: message}, Timestamp: core.NowMillis()}
					behavior = nil
					admission = FreshPrompt
					firstAttempt = true
					continue
				}
				if thresholdChecks.Load() && !handles.TurnAgent.HasQueuedMessages() && e.RunAutoCompaction(ctx, episode.route, trackedEmit) == AutoCompactionCancelled {
					return context.Canceled
				}
			}
			blockers := e.refreshGoalContinuationWork()
			if _, err := e.admitGoalContinuationWith(ctx, core.ContinuationTriggerTurnEnd, blockers, goalAdmission); err != nil {
				return errors.Join(promptErr, err)
			}
		}
		return promptErr
	}
}

// RunCompaction implements SessionEngine for manual compact requests.
func (e *AgentSessionEngine) RunCompaction(ctx context.Context, request CompactionRequest) (CompactionOutcome, error) {
	if e.operations != nil {
		e.operations.mu.RLock()
		run := e.operations.runCompaction
		e.operations.mu.RUnlock()
		if run != nil {
			manualCtx, cancel := context.WithCancel(ctx)
			controller := e.SetManualCompactionAbort(cancel)
			defer cancel()
			defer e.clearManualCompactionAbort(controller)
			return run(manualCtx, request)
		}
	}
	var model types.Model
	var apiKey *string
	if request.Model != nil {
		model, apiKey = *request.Model, request.APIKey
	} else {
		var err error
		model, err = e.SessionModel()
		if err != nil {
			return CompactionOutcome{Kind: "failed", Error: err.Error()}, nil
		}
		model, apiKey = e.ResolveRequestTarget(model)
	}
	manualCtx, manualCancel := context.WithCancel(ctx)
	manualController := e.SetManualCompactionAbort(manualCancel)
	defer manualCancel()
	defer e.clearManualCompactionAbort(manualController)
	ctx = manualCtx
	if err := e.EnsureCoreSessionAsync(ctx, model); err != nil {
		if ctx.Err() != nil || agent.IsAbortError(err) {
			return CompactionOutcome{Kind: "aborted"}, nil
		}
		return CompactionOutcome{Kind: "failed", Error: err.Error()}, nil
	}
	handles := e.BuiltHandles()
	if handles == nil || handles.Session == nil || handles.Session.Session == nil || handles.Session.Session.Session == nil || handles.TurnAgent == nil {
		return CompactionOutcome{Kind: "failed", Error: "session not built"}, nil
	}
	live := handles.Session.Session
	session := live.Session
	controller := agent.NewAbortController()
	signal := controller.Signal()
	stopAbort := context.AfterFunc(ctx, controller.Abort)
	defer stopAbort()
	options := core.CompactOptions{Model: model, APIKey: apiKey, CustomInstructions: request.CustomInstructions, Settings: live.Compaction, Abort: &signal, Auxiliary: live.AuxiliaryModel, SemanticEdges: live.SemanticEdges}
	if sink := live.CompactionSummarySink; sink != nil {
		options.SummaryDelta = *sink
	}
	if digest := live.HarnessDigest; digest != nil {
		options.HarnessDigest = &core.HarnessDigestInputs{Context: *digest, Terms: core.HarnessQueryTerms{}}
	}
	attempt, err := core.PrepareAttempt(session, options)
	if err != nil {
		if agent.IsAbortError(err) || ctx.Err() != nil {
			return CompactionOutcome{Kind: "aborted"}, nil
		}
		return CompactionOutcome{Kind: "failed", Error: err.Error()}, nil
	}
	started := time.Now()
	prepared, err := agent.RaceWithAbort(ctx, func(context.Context) (core.PreparedCompaction, error) {
		return core.SummarizeAttempt(attempt, options, &core.SummaryBill{})
	}, signal)
	if err != nil {
		if agent.IsAbortError(err) || ctx.Err() != nil {
			return CompactionOutcome{Kind: "aborted"}, nil
		}
		return CompactionOutcome{Kind: "failed", Error: err.Error()}, nil
	}
	committed, err := core.CommitAttempt(session, &attempt, prepared, &signal)
	if err != nil {
		if agent.IsAbortError(err) || ctx.Err() != nil {
			return CompactionOutcome{Kind: "aborted"}, nil
		}
		return CompactionOutcome{Kind: "failed", Error: err.Error()}, nil
	}
	if !committed {
		return CompactionOutcome{Kind: "skipped", Message: "session changed while compaction was running"}, nil
	}
	handles.TurnAgent.MutateMessages(func(messages *[]agent.AgentMessage) { *messages = core.RebuiltContextAfterCompaction(session) })
	ipythonState, err := core.SyncAfterCompaction(live.KernelState, session, handles.TurnAgent)
	if err != nil {
		return CompactionOutcome{Kind: "failed", Error: err.Error()}, nil
	}
	live.MarkCompactAutoRefinePending()
	run := &CompactionRun{DurationMS: uint64(time.Since(started).Milliseconds())}
	run.Result, err = json.Marshal(map[string]any{
		"summary": prepared.Result.Summary, "firstKeptEntryId": prepared.Result.FirstKeptEntryID, "tokensBefore": prepared.Result.TokensBefore,
	})
	if err != nil {
		return CompactionOutcome{}, err
	}
	run.Entry, err = json.Marshal(prepared.Entry)
	if err != nil {
		return CompactionOutcome{}, err
	}
	run.Result, err = CompactionResultValue(run.Result, run.Entry)
	if err != nil {
		return CompactionOutcome{}, err
	}
	if prepared.Result.Usage != nil {
		run.Usage, err = json.Marshal(prepared.Result.Usage)
		if err != nil {
			return CompactionOutcome{}, err
		}
	}
	if ipythonState != nil {
		run.IpythonState, err = json.Marshal(ipythonState)
		if err != nil {
			return CompactionOutcome{}, err
		}
	}
	return CompactionOutcome{Kind: "compacted", Run: run}, nil
}

// RunRefinement implements the worker refinement command without reserving a user turn.
func (e *AgentSessionEngine) RunRefinement(options core.RefineOptions) (core.RefinementResult, error) {
	model, err := e.SessionModel()
	if err != nil {
		return core.RefinementResult{}, err
	}
	model, apiKey := e.ResolveRequestTarget(model)
	if err := e.EnsureCoreSessionAsync(context.Background(), model); err != nil {
		return core.RefinementResult{}, err
	}
	handles := e.LiveHandles()
	if handles == nil || handles.Session == nil || handles.Session.Session == nil {
		return core.RefinementResult{}, errors.New("session not built")
	}
	pending := handles.Session.Session.StartRPCRefinement(options, model, apiKey)
	result, ok := <-pending
	if !ok {
		return core.RefinementResult{}, errors.New("refinement task returned no result")
	}
	if result.Err != nil {
		return core.RefinementResult{}, fmt.Errorf("refinement task failed: %w", result.Err)
	}
	return result.Value.Result, nil
}

// RunSideQuestion implements SessionEngine for detached question turns.
func (e *AgentSessionEngine) RunSideQuestion(ctx context.Context, request SideQuestionRequest, emit func(string) bool) (string, error) {
	return e.operations.RunSideQuestion(ctx, request, emit)
}

// AbortInFlightTurn implements SessionEngine cancellation.
func (e *AgentSessionEngine) AbortInFlightTurn() {
	if e.operations != nil {
		e.operations.AbortInFlightTurn()
	}
}

// SetQueueModes implements SessionEngine's live queue-policy update.
func (e *AgentSessionEngine) SetQueueModes(steering, followUp string) {
	if e.operations != nil {
		e.operations.SetQueueModes(steering, followUp)
	}
}

// RestoreSessionModel reloads the active session's persisted model choice.
func (e *AgentSessionEngine) RestoreSessionModel(path string) error {
	e.SetSessionFile(&path)
	e.RestoreSessionModelWithContext(path, nil)
	return nil
}

// RestoreSessionModelWithContext restores saved model/thinking values unless create flags pin them.
func (e *AgentSessionEngine) RestoreSessionModelWithContext(path string, preRead *SavedSessionContext) {
	if path == "" {
		return
	}
	e.modelSelection.Restore()
	e.invalidateDaybreak()
	var saved *SavedSessionContext
	if preRead != nil {
		saved = preRead
	} else {
		saved = SavedSessionContextForFile(path)
	}
	if saved == nil {
		return
	}
	selection := e.modelSelection.Current()
	if selection.Thinking == nil && saved.Thinking != nil {
		level := *saved.Thinking
		e.modelSelection.Configure(EngineModelSelection{Thinking: &level})
	}
	if e.modelSelection.Current().Model != nil || saved.Model == nil {
		return
	}
	provider, modelID := saved.Model[0], saved.Model[1]
	e.modelRegistryMu.RLock()
	registry := e.modelRegistry
	e.modelRegistryMu.RUnlock()
	var restored *types.Model
	if registry != nil {
		restored = core.FindExactModelReferenceMatch(provider+"/"+modelID, registry.GetAll())
	}
	decision := RestoredSessionModel{SessionFile: path}
	if restored != nil {
		p, id := restored.Provider, restored.ID
		decision.Provider, decision.Model = &p, &id
	} else {
		e.restoredModelMu.Lock()
		e.restoredModel = &RestoredSessionModel{SessionFile: path}
		e.restoredModelMu.Unlock()
		message := fmt.Sprintf("Could not restore model %s/%s", provider, modelID)
		if fallback, err := e.ResolveModel(); err == nil {
			message = fmt.Sprintf("%s. Using %s/%s", message, fallback.Provider, fallback.ID)
		}
		fmt.Fprintln(os.Stderr, message)
		decision.FallbackMessage = &message
	}
	e.restoredModelMu.Lock()
	e.restoredModel = &decision
	e.restoredModelMu.Unlock()
	e.modelSelection.InvalidateEffectiveThinking()
	_ = e.EffectiveThinkingLevel()
}

// ModelFallbackMessage returns the restore warning only for the current session file.
func (e *AgentSessionEngine) ModelFallbackMessage() *string {
	e.restoredModelMu.RLock()
	decision := e.restoredModel
	e.restoredModelMu.RUnlock()
	if decision == nil || decision.FallbackMessage == nil {
		return nil
	}
	path := e.SessionFile()
	current := ""
	if path != nil {
		current = *path
	}
	if decision.SessionFile != current {
		return nil
	}
	message := *decision.FallbackMessage
	return &message
}

// CurrentSelection returns the worker's explicit model-selection state.
func (e *AgentSessionEngine) CurrentSelection() EngineModelSelection {
	return e.modelSelection.Current()
}

// ConfigureModel applies only explicitly supplied fields and invalidates thinking resolution.
func (e *AgentSessionEngine) ConfigureModel(selection EngineModelSelection) {
	before := e.daybreakIdentity()
	e.modelSelection.Configure(selection)
	if before != e.daybreakIdentity() {
		e.invalidateDaybreak()
	}
}

// ConfigureCreateModel folds initial flags into both live configuration and restore fallback.
func (e *AgentSessionEngine) ConfigureCreateModel(selection EngineModelSelection) {
	before := e.daybreakIdentity()
	e.modelSelection.ConfigureCreate(selection)
	if before != e.daybreakIdentity() {
		e.invalidateDaybreak()
	}
}

// ConfigureServiceTier updates the live service-tier setting.
func (e *AgentSessionEngine) ConfigureServiceTier(tier *types.ServiceTier) {
	e.serviceTierMu.Lock()
	defer e.serviceTierMu.Unlock()
	if tier == nil {
		e.serviceTier = nil
		return
	}
	value := *tier
	e.serviceTier = &value
}

// ServiceTier returns the current service-tier selection.
func (e *AgentSessionEngine) ServiceTier() *types.ServiceTier {
	e.serviceTierMu.RLock()
	defer e.serviceTierMu.RUnlock()
	if e.serviceTier == nil {
		return nil
	}
	value := *e.serviceTier
	return &value
}

// SetModelRegistry installs available models used to validate live switches.
func (e *AgentSessionEngine) SetModelRegistry(registry *core.ModelRegistry) {
	e.modelRegistryMu.Lock()
	e.daybreakEpoch.Add(1)
	e.modelRegistry = registry
	e.modelRegistryMu.Unlock()
	if e.daybreakRequested.Load() {
		e.refreshDaybreakAsync()
	}
}

// SetModelApply installs the provider/session swap performed by a live model switch.
func (e *AgentSessionEngine) SetModelApply(apply func(types.Model, string) error) {
	e.modelRegistryMu.Lock()
	e.modelApply = apply
	e.modelRegistryMu.Unlock()
}

// SwitchModel validates, installs the provider target, then updates the live session model.
func (e *AgentSessionEngine) SwitchModel(selection EngineModelSelection) (success bool) {
	previous := e.modelSelection.Current()
	thinking, cached := e.modelSelection.EffectiveThinking()
	defer func() {
		if !success {
			e.modelSelection.restoreSelection(previous, thinking, cached)
			e.invalidateDaybreak()
			e.syncChildModelPolicy()
		}
	}()
	if selection.Provider != nil && selection.Model != nil {
		e.modelRegistryMu.RLock()
		registry := e.modelRegistry
		e.modelRegistryMu.RUnlock()
		if registry == nil || core.FindExactModelReferenceMatch(*selection.Provider+"/"+*selection.Model, registry.GetAll()) == nil {
			return false
		}
	}
	e.ConfigureModel(selection)
	model, err := e.ResolveModel()
	if err != nil {
		return false
	}
	return e.switchResolvedModel(model)
}

func (e *AgentSessionEngine) switchResolvedModel(model types.Model) (success bool) {
	previous := e.modelSelection.Current()
	thinking, cached := e.modelSelection.EffectiveThinking()
	defer func() {
		if !success {
			e.modelSelection.restoreSelection(previous, thinking, cached)
			e.invalidateDaybreak()
			e.syncChildModelPolicy()
		}
	}()
	e.ConfigureModel(EngineModelSelection{Provider: &model.Provider, Model: &model.ID})
	handles := e.LiveHandles()
	var loopModel agent.Model
	if handles != nil && handles.TurnAgent != nil {
		var ok bool
		loopModel, ok = core.JSONRoundTrip[types.Model, agent.Model](model)
		if !ok {
			return false
		}
	}
	level := e.EffectiveThinkingLevel()
	e.modelRegistryMu.RLock()
	apply := e.modelApply
	e.modelRegistryMu.RUnlock()
	if apply != nil {
		if err := apply(model, level); err != nil {
			return false
		}
	}
	if handles != nil && handles.TurnAgent != nil {
		handles.TurnAgent.SetModelAndThinkingLevel(loopModel, agent.ThinkingLevel(level))
	}
	if handles != nil && handles.Session != nil && handles.Session.TurnBoundary != nil {
		handles.Session.UpdateModelFacts(&model)
	}
	if e.children != nil {
		e.children.SetModel(model.Provider + "/" + model.ID)
	}
	return true
}

// ModelContextWindow returns the resolved model's configured context limit.
func (e *AgentSessionEngine) ModelContextWindow() *uint64 {
	model, err := e.ResolveModel()
	if err != nil {
		return nil
	}
	limit := model.ContextWindow
	return &limit
}

// RetainedToolOutput exposes the live session's accounting snapshot.
func (e *AgentSessionEngine) RetainedToolOutput() *core.ToolOutputStats {
	handles := e.BuiltHandles()
	if handles == nil || handles.Session == nil || handles.Session.ToolOutputStats == nil {
		return nil
	}
	stats := handles.Session.RetainedToolOutput()
	return &stats
}

// CreationModel returns the effective initial provider/model pair when available.
func (e *AgentSessionEngine) CreationModel() (string, string, bool) {
	selection := e.modelSelection.Initial()
	if selection.Provider == nil || selection.Model == nil {
		return "", "", false
	}
	return *selection.Provider, *selection.Model, true
}

// SetSessionSummary updates the live sender identity projection.
func (e *AgentSessionEngine) SetSessionSummary(summary map[string]any) {
	e.ownSummaryMu.Lock()
	defer e.ownSummaryMu.Unlock()
	copy := make(map[string]any, len(summary))
	for k, v := range summary {
		copy[k] = v
	}
	e.ownSummary = copy
}

// SessionSummary returns a defensive copy of the current sender identity projection.
func (e *AgentSessionEngine) SessionSummary() map[string]any {
	e.ownSummaryMu.Lock()
	defer e.ownSummaryMu.Unlock()
	if e.ownSummary == nil {
		return nil
	}
	copy := make(map[string]any, len(e.ownSummary))
	for k, v := range e.ownSummary {
		copy[k] = v
	}
	return copy
}

// ProgressNote returns the newest accepted note from the built session.
func (e *AgentSessionEngine) ProgressNote() *string {
	handles := e.BuiltHandles()
	if handles == nil || handles.ProgressNotes == nil {
		return nil
	}
	note := handles.ProgressNotes.LatestNote()
	if note == nil {
		return nil
	}
	text := note.Message
	return &text
}

// ClearProgressNote clears the current note while retaining its throttle clock.
func (e *AgentSessionEngine) ClearProgressNote() {
	if handles := e.BuiltHandles(); handles != nil && handles.ProgressNotes != nil {
		handles.ProgressNotes.Clear()
	}
}

func (e *AgentSessionEngine) beginChildTurn()            { e.childTurnReplied.Store(false) }
func (e *AgentSessionEngine) noteParentMessage()         { e.childTurnReplied.Store(true) }
func (e *AgentSessionEngine) childTurnNeedsNotice() bool { return !e.childTurnReplied.Load() }

// SetTurnLifecycleHooks installs worker-specific child wake and reply signals.
func (e *AgentSessionEngine) SetTurnLifecycleHooks(start, done func(), markReply func(string)) {
	e.wiringMu.Lock()
	e.onTurnStart = start
	e.onTurnDone = done
	e.markChildReply = markReply
	e.wiringMu.Unlock()
}

// MarkChildReply forwards the reply and reports whether it matched a tracked child.
func (e *AgentSessionEngine) MarkChildReply(activeSessionID string) bool {
	matched := e.children != nil && e.children.markReplied(activeSessionID)
	e.wiringMu.RLock()
	mark := e.markChildReply
	e.wiringMu.RUnlock()
	if mark != nil {
		mark(activeSessionID)
	}
	return matched
}

// WorkflowHost returns the daemon-backed child host used for local workflow execution.
func (e *AgentSessionEngine) WorkflowHost() (*SupervisorChildSessions, error) {
	if e.children == nil {
		return nil, errors.New("Named workflows require a daemon-backed agent session")
	}
	return e.children, nil
}

// OnTurnStart notifies child workers that the parent has started a new turn.
func (e *AgentSessionEngine) OnTurnStart() {
	e.wiringMu.RLock()
	notify := e.onTurnStart
	e.wiringMu.RUnlock()
	if notify != nil {
		notify()
	}
}

// OnTurnDone clears admission-bound state and releases children waiting at the boundary.
func (e *AgentSessionEngine) OnTurnDone() {
	e.RetryGoalContinuation()
	e.FinishPromptContextAdoption(e.PromptContextBoundary())
	e.turnBoundary.Clear()
	e.wiringMu.RLock()
	notify := e.onTurnDone
	e.wiringMu.RUnlock()
	if notify != nil {
		notify()
	}
}

// RebuildSessionContext adopts a moved branch or parks it for the next lazy build.
func (e *AgentSessionEngine) RebuildSessionContext(entries []types.FileEntry, reload core.GoalBranchReload) error {
	e.buildMu.Lock()
	defer e.buildMu.Unlock()
	return e.rebuildSessionContextLocked(entries, reload)
}

func (e *AgentSessionEngine) rebuildSessionContextIfCurrent(entries []types.FileEntry, reload core.GoalBranchReload, current func() bool) error {
	e.buildMu.Lock()
	defer e.buildMu.Unlock()
	if !current() {
		return errEngineSessionReplaced
	}
	return e.rebuildSessionContextLocked(entries, reload)
}

func (e *AgentSessionEngine) rebuildSessionContextLocked(entries []types.FileEntry, reload core.GoalBranchReload) error {
	if e.session == nil {
		e.pendingBranch = &sessionBranchRebuild{entries: append([]types.FileEntry(nil), entries...), reload: reload}
		return nil
	}
	if live, ok := e.session.(*core.SessionEngine); ok {
		handles := e.LiveHandles()
		e.reloadedGoalUpdate = nil
		return live.RebuildBranchContext(entries, reload, func(goal types.GoalState) {
			e.reloadedGoalUpdate = handles.publishGoal(&goal)
		})
	}
	return errors.New("session branch rebuild is unavailable")
}

// GoalUpdateAfterRebuild consumes the goal announcement published by the last rebuild.
func (e *AgentSessionEngine) GoalUpdateAfterRebuild() json.RawMessage {
	e.buildMu.Lock()
	defer e.buildMu.Unlock()
	update := e.reloadedGoalUpdate
	e.reloadedGoalUpdate = nil
	return update
}

// ConfigureAutonomousRuntime replaces worker autonomous state from create options.
func (e *AgentSessionEngine) ConfigureAutonomousRuntime(config *core.AgentAutonomousConfig, defaults *core.AgentAutonomousConfig) {
	e.autonomousStateMu.Lock()
	e.autonomousState = core.CreateAutonomousRuntimeState(config, defaults)
	e.autonomousStateMu.Unlock()
}

// AutonomousStatus snapshots the live autonomous limits and counters.
func (e *AgentSessionEngine) AutonomousStatus() core.AgentAutonomousStatus {
	e.autonomousStateMu.Lock()
	defer e.autonomousStateMu.Unlock()
	return core.AutonomousStatus(&e.autonomousState)
}

// AccountAutonomousMessage charges successful provider usage to enabled autonomous runs.
func (e *AgentSessionEngine) AccountAutonomousMessage(inputTokens, outputTokens uint64, errored bool) {
	e.autonomousStateMu.Lock()
	defer e.autonomousStateMu.Unlock()
	e.autonomousDriverMu.RLock()
	driver := e.autonomousDriver
	e.autonomousDriverMu.RUnlock()
	driver.AccountMessage(&e.autonomousState, inputTokens, outputTokens, errored)
}

// AfterAutonomousTurn applies configured gates and limits to one settled turn.
func (e *AgentSessionEngine) AfterAutonomousTurn(ctx context.Context, stopReason string) core.AutonomousFollowUp {
	e.autonomousStateMu.Lock()
	defer e.autonomousStateMu.Unlock()
	e.autonomousDriverMu.RLock()
	driver := e.autonomousDriver
	e.autonomousDriverMu.RUnlock()
	return driver.AfterTurn(ctx, &e.autonomousState, stopReason)
}

// TeardownForReplacement retires the current runtime so its next use rebuilds cold.
func (e *AgentSessionEngine) TeardownForReplacement(ctx context.Context) error {
	return e.RetireSessionRuntime(ctx)
}

// ACPMCPManager exposes the shared MCP manager adopted by the live session.
func (e *AgentSessionEngine) ACPMCPManager() *core.MCPManager {
	e.buildMu.Lock()
	session := e.session
	e.buildMu.Unlock()
	if engine, ok := session.(*core.SessionEngine); ok {
		return engine.MCPManager
	}
	return nil
}

// SetAutoCompactionAbort installs and returns the controller for one compaction run.
func (e *AgentSessionEngine) SetAutoCompactionAbort(cancel func()) *autoCompactionAbortController {
	controller := &autoCompactionAbortController{cancel: cancel}
	e.wiringMu.Lock()
	e.autoCompactionAbort = controller
	e.wiringMu.Unlock()
	return controller
}

// AbortAutoCompaction cancels only the currently active automatic compaction.
func (e *AgentSessionEngine) AbortAutoCompaction() {
	e.wiringMu.RLock()
	controller := e.autoCompactionAbort
	e.wiringMu.RUnlock()
	controller.abort()
}

// IsQuotaParked reports whether a future quota wake currently blocks calls.
func (e *AgentSessionEngine) IsQuotaParked(now time.Time) bool {
	return QuotaParked(e.QuotaPark(), now)
}

// HasRunningSubagents reports whether any registered child is still running.
func (e *AgentSessionEngine) HasRunningSubagents() bool {
	if e.children == nil {
		return false
	}
	for _, record := range e.children.List() {
		if record.State.IsRunning() {
			return true
		}
	}
	return false
}

// ConfigureRLMIdentity validates and installs the worker's recursion provenance.
func (e *AgentSessionEngine) ConfigureRLMIdentity(identity RlmSessionIdentity) error {
	if identity.Thinking != nil && types.ThinkingLevelFromStr(*identity.Thinking) == nil {
		return fmt.Errorf("unknown thinking level %q", *identity.Thinking)
	}
	e.rlmDepth.Store(identity.RLMDepth)
	e.factoryChild.Store(identity.FactoryChild)
	if identity.CWD != nil {
		e.SetCWD(*identity.CWD)
	}
	maxDepth, source := core.ResolveRlmMaxDepth(identity.SessionFile, identity.RLMMaxDepth, e.CWD(), e.config.AgentDir)
	runtimeDepth := uint32(min(maxDepth, uint64(^uint32(0))))
	e.rlmMaxDepth.Store(&engineRLMMaxDepth{value: runtimeDepth, source: source})
	if identity.SessionFile != nil {
		e.SetSessionFile(identity.SessionFile)
	}
	e.wiringMu.Lock()
	e.childScript = cloneString(identity.ChildScript)
	e.semanticIdentity = nil
	if identity.SessionID != nil && *identity.SessionID != "" {
		semantic := core.SemanticEdgeIdentity{SessionID: *identity.SessionID, AgentDir: e.config.AgentDir}
		var artifactDir, childDir *string
		if identity.SessionFile != nil && *identity.SessionFile != "" {
			artifactDir = core.SessionArtifactDirForLog(*identity.SessionFile)
			if identity.SemanticSpawn != nil {
				childDir = new(filepath.Dir(*identity.SessionFile))
			}
		}
		if spawn := identity.SemanticSpawn; spawn != nil {
			semantic.ParentSessionID = cloneString(spawn.ParentSessionID)
			semantic.SpawnedByRequestID = cloneString(spawn.SpawnedByRequestID)
		}
		semantic.LedgerPath = core.SemanticEdgeLedgerPath(childDir, artifactDir)
		e.semanticIdentity = &semantic
	}
	e.wiringMu.Unlock()
	if e.children != nil {
		e.children.SetIdentity(ParentIdentity{RLMDepth: identity.RLMDepth, RLMMaxDepth: runtimeDepth, CWD: identity.CWD, SessionID: identity.SessionID, SessionFile: identity.SessionFile, Thinking: identity.Thinking, ChildScript: identity.ChildScript})
		e.children.reopenWorkflows()
	}
	if identity.Thinking != nil {
		e.modelSelection.Configure(EngineModelSelection{Thinking: identity.Thinking})
	}
	return nil
}

type engineRLMMaxDepth struct {
	value  uint32
	source string
}

func (e *AgentSessionEngine) rlmMaxDepthValue() uint32 {
	if depth := e.rlmMaxDepth.Load(); depth != nil {
		return depth.value
	}
	return 0
}

// RLMMaxDepthStatus exposes the effective recursion budget and its source.
func (e *AgentSessionEngine) RLMMaxDepthStatus() map[string]any {
	if depth := e.rlmMaxDepth.Load(); depth != nil {
		return map[string]any{"maxDepth": depth.value, "source": depth.source}
	}
	return map[string]any{"maxDepth": uint32(0), "source": ""}
}

// SetRLMMaxDepth updates the live limit, persists session state, and optionally saves a global default.
func (e *AgentSessionEngine) SetRLMMaxDepth(maxDepth uint64, global bool) *string {
	runtimeDepth := ^uint32(0)
	if maxDepth <= uint64(runtimeDepth) {
		runtimeDepth = uint32(maxDepth)
	}
	e.rlmMaxDepth.Store(&engineRLMMaxDepth{value: runtimeDepth, source: "chat"})
	e.PersistMaxDepthState(maxDepth)
	if global {
		return e.WriteGlobalRLMMaxDepth(maxDepth)
	}
	return nil
}

// RLMDepth returns this worker's recursion depth.
func (e *AgentSessionEngine) RLMDepth() uint32 { return e.rlmDepth.Load() }

// FactoryChild reports whether this worker was launched for a factory child.
func (e *AgentSessionEngine) FactoryChild() bool { return e.factoryChild.Load() }

// SetGoalQueuePurge installs the worker's removal of queued goal contexts.
func (e *AgentSessionEngine) SetGoalQueuePurge(purge func() error) {
	e.wiringMu.Lock()
	e.goalQueuePurge = purge
	e.wiringMu.Unlock()
}

// PurgeQueuedGoalContexts withdraws all goal-minted queue rows.
func (e *AgentSessionEngine) PurgeQueuedGoalContexts() error {
	if e.goalContinuation != nil {
		return e.goalContinuation.Clear()
	}
	e.wiringMu.RLock()
	purge := e.goalQueuePurge
	e.wiringMu.RUnlock()
	if purge != nil {
		return purge()
	}
	return nil
}

// CanPassivateWorker is true only when no turn or continuation work can be lost.
func (e *AgentSessionEngine) CanPassivateWorker() bool {
	if e.ActiveTurns() != 0 || !e.settledPassivationGatesPass() || e.autonomousContinuation.Held() || e.HasRegisteredJobs() {
		return false
	}
	return e.children == nil || len(e.children.List()) == 0
}

func (e *AgentSessionEngine) settledPassivationGatesPass() bool {
	if e.children != nil && e.children.hasActiveWorkflows() {
		return false
	}
	return e.goalContinuation.SettledPassivationGates()
}

// ReleaseSettledChildKernel releases the core kernel only after passivation gates settle.
func (e *AgentSessionEngine) ReleaseSettledChildKernel(ctx context.Context) error {
	if e.ActiveTurns() != 0 || !e.settledPassivationGatesPass() || e.autonomousContinuation.Held() || e.HasRegisteredJobs() {
		return nil
	}
	if handles := e.LiveHandles(); handles != nil && handles.KernelRelease != nil {
		_ = handles.KernelRelease(ctx)
	}
	return nil
}

// ScheduleBoundaryCompaction arms one compaction for the next settled turn boundary.
func (e *AgentSessionEngine) ScheduleBoundaryCompaction(instructions *string) bool {
	return e.turnBoundary.ScheduleCompactionIfAbsent(instructions)
}

// SetGoalContinuationHooks binds the goal driver mint and pending-handle operations.
func (e *AgentSessionEngine) SetGoalContinuationHooks(mint func(context.Context) (*GoalContinuation, error), clear func(), handle func() *atomic.Bool, release func(*atomic.Bool)) {
	e.wiringMu.Lock()
	e.goalContinuationMint = mint
	e.goalContinuationClear = clear
	e.goalContinuationHandle = handle
	e.goalContinuationRelease = release
	e.wiringMu.Unlock()
}

// MintPostCompactionGoalContinuation asks the live goal driver for its next durable continuation.
func (e *AgentSessionEngine) MintPostCompactionGoalContinuation(ctx context.Context) (*GoalContinuation, error) {
	e.wiringMu.RLock()
	mint := e.goalContinuationMint
	e.wiringMu.RUnlock()
	if mint == nil {
		return nil, nil
	}
	return mint(ctx)
}

// ClearPendingGoalContinuation withdraws any queued continuation in the driver.
func (e *AgentSessionEngine) ClearPendingGoalContinuation() error {
	if e.goalContinuation != nil {
		if err := e.goalContinuation.Clear(); err != nil {
			return err
		}
	}
	e.wiringMu.RLock()
	clear := e.goalContinuationClear
	e.wiringMu.RUnlock()
	if clear != nil {
		clear()
	}
	return nil
}

// GoalPendingHandle returns the guard for the currently pending goal continuation.
func (e *AgentSessionEngine) GoalPendingHandle() *atomic.Bool {
	e.wiringMu.RLock()
	handle := e.goalContinuationHandle
	e.wiringMu.RUnlock()
	if handle == nil {
		return nil
	}
	return handle()
}

// ReleaseGoalContinuationHandle releases exactly the admission guard that minted the row.
func (e *AgentSessionEngine) ReleaseGoalContinuationHandle(handle *atomic.Bool) {
	e.wiringMu.RLock()
	release := e.goalContinuationRelease
	e.wiringMu.RUnlock()
	if release != nil {
		release(handle)
	}
}

// ControlGoal applies a get/pause/resume/update/stop request through the built goal driver.
func (e *AgentSessionEngine) ControlGoal(_ context.Context, request GoalControlRequest) (GoalControlOutcome, error) {
	handles := e.LiveHandles()
	if handles == nil || handles.Session == nil {
		return GoalControlOutcome{}, errors.New("this session is not running")
	}
	state, next, err := handles.Session.ControlGoal(request.Operation, request.Objective, request.TokenBudget)
	if err != nil {
		return GoalControlOutcome{}, err
	}
	if state.Status != types.GoalStatusActive {
		e.CancelGoalBackoffWake()
	}
	if next != nil {
		customMessage, err := json.Marshal(next)
		if err != nil {
			return GoalControlOutcome{}, err
		}
		if err := e.AdmitGoal(GoalTurnEndWork{Request: PromptRequest{Source: "user", CustomMessage: customMessage}}); err != nil {
			return GoalControlOutcome{}, err
		}
	}
	response, err := json.Marshal(core.GoalHostResult(state, false))
	if err != nil {
		return GoalControlOutcome{}, err
	}
	update := handles.publishGoal(&state)
	if update == nil {
		return GoalControlOutcome{Response: response}, nil
	}
	return GoalControlOutcome{Response: response, GoalUpdate: &update}, nil
}

// GoalStateValue returns the live session's goal, or an idle goal before the session is built.
// GoalStateValue never waits for the goal lock: callers hold the worker lock, and goal commands
// take the goal lock before the worker lock. While a goal change is in flight it reports the
// last goal it read.
func (e *AgentSessionEngine) GoalStateValue() any {
	if handles := e.LiveHandles(); handles != nil && handles.Goal.Driver != nil {
		return handles.Goal.Driver.PublishedState()
	}
	return types.GoalState{Status: types.GoalStatusIdle}
}

var _ SessionEngine = (*AgentSessionEngine)(nil)

// RunBranchSummary generates a side-effect-free summary of the supplied branch entries.
func (e *AgentSessionEngine) RunBranchSummary(ctx context.Context, request BranchSummaryRequest) BranchSummaryOutcome {
	model, err := e.SessionModel()
	if err != nil {
		return BranchSummaryOutcome{Kind: "failed", Error: err.Error()}
	}
	model, apiKey := e.ResolveRequestTarget(model)
	entries := make([]types.FileEntry, 0, len(request.Entries))
	for _, raw := range request.Entries {
		var entry types.FileEntry
		if err := json.Unmarshal(raw, &entry); err != nil {
			return BranchSummaryOutcome{Kind: "failed", Error: err.Error()}
		}
		entries = append(entries, entry)
	}
	reserveTokens := core.DefaultBranchReserveTokens
	settings := core.NewSettingsManager(core.NewFileSettingsStorage(e.config.CWD, e.config.AgentDir)).BranchSummarySettings()
	if settings.ReserveTokens != nil {
		reserveTokens = *settings.ReserveTokens
	}
	sessionID := request.SessionID
	result := core.GenerateBranchSummary(ctx, entries, core.GenerateBranchSummaryOptions{
		Model: &model, APIKey: apiKey, CustomInstructions: request.CustomInstructions,
		ReplaceInstructions: request.ReplaceInstructions, ReserveTokens: reserveTokens,
		Auxiliary: &core.AuxiliaryModelContext{Cwd: e.config.CWD, AgentDir: e.config.AgentDir}, SessionID: &sessionID,
	})
	if result.Aborted {
		return BranchSummaryOutcome{Kind: "aborted"}
	}
	if result.Error != nil {
		return BranchSummaryOutcome{Kind: "failed", Error: *result.Error}
	}
	summary := "No summary generated"
	if result.Summary != nil {
		summary = *result.Summary
	}
	run := &BranchSummaryRun{Summary: summary}
	if result.Usage != nil {
		if usage, err := json.Marshal(result.Usage); err == nil {
			run.Usage = usage
		}
	}
	if details, err := json.Marshal(core.BranchSummaryDetails{ReadFiles: result.ReadFiles, ModifiedFiles: result.ModifiedFiles}); err == nil {
		run.Details = details
	}
	if result.Model != nil {
		run.Model = []string{result.Model[0], result.Model[1]}
	}
	return BranchSummaryOutcome{Kind: "complete", Run: run}
}
