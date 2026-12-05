package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// RetryDelay waits for the provider backoff unless the caller cancels first.
func RetryDelay(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// TurnAttemptResult captures settled assistant output or cancellation/failure.
type TurnAttemptResult struct {
	Message any
	Err     error
	Aborted bool
}

// ModelTurnOptions supplies the retry-driver policy and model targets for one turn.
type ModelTurnOptions struct {
	Admission            TurnAdmission
	Prompt               TurnPrompt
	QuickRetry           core.ProviderRetryPolicy
	QuickRetryConfigured bool
	Failover             core.ProviderFailoverPolicy
	FailoverConfigured   bool
	QuotaPark            core.ProviderParkPolicy
	QuotaParkConfigured  bool
	Candidates           []agent.Model
	PreflightModel       *types.Model
	Emit                 func(EngineEvent) bool
	OnRetryEvent         func(core.AutoRetryEvent)
	RunOnce              func(first bool, pendingModelChanges []types.ModelChangeEntry) (TurnOnce, error)
	ThresholdYielded     func() bool
	PendingBoundary      func() bool
	SteeringPending      func() bool
	Aborted              func() bool
	RunAutoCompaction    func(emit func(EngineEvent) bool) AutoCompactionRun
}

// resolveModelTurnCandidates derives the same-model cross-provider chain under the worker allowlist.
func resolveModelTurnCandidates(current types.Model, registry *core.ModelRegistry, allowlist DaemonAllowlist, configured []agent.Model) ([]agent.Model, error) {
	if configured != nil {
		return configured, nil
	}
	if registry == nil {
		return nil, nil
	}
	var candidates []agent.Model
	for _, candidate := range core.FailoverCandidates(&current, registry.GetAvailable()) {
		if !allowlist.Allows(candidate.Provider + "/" + candidate.ID) {
			continue
		}
		encoded, err := json.Marshal(candidate)
		if err != nil {
			return nil, err
		}
		var target agent.Model
		if err := json.Unmarshal(encoded, &target); err != nil {
			return nil, err
		}
		candidates = append(candidates, target)
	}
	return candidates, nil
}

// RunModelTurn applies auth recovery, provider retries/failover and quota parking
// around the caller's single-attempt turn runner.
func (e *AgentSessionEngine) RunModelTurn(ctx context.Context, options ModelTurnOptions) TurnResult {
	if options.RunOnce == nil {
		return TurnResult{Kind: AgentTurnFailed, Err: "model turn runner is unavailable"}
	}
	model, err := e.ResolveModel()
	if err != nil {
		return TurnResult{Kind: AgentTurnFailed, Err: err.Error()}
	}
	settings := core.NewSettingsManager(core.NewFileSettingsStorage(e.config.CWD, e.config.AgentDir))
	settingsJSON, err := json.Marshal(settings.Settings())
	if err != nil {
		return TurnResult{Kind: AgentTurnFailed, Err: err.Error()}
	}
	var settingsValues struct {
		Retry *core.RetrySettings `json:"retry"`
	}
	if err := json.Unmarshal(settingsJSON, &settingsValues); err != nil {
		return TurnResult{Kind: AgentTurnFailed, Err: err.Error()}
	}
	quickRetry := options.QuickRetry
	if !options.QuickRetryConfigured && quickRetry == (core.ProviderRetryPolicy{}) {
		quickRetry = core.DefaultProviderRetryPolicy
		if retry := settingsValues.Retry; retry != nil {
			if retry.Enabled != nil {
				quickRetry.Enabled = *retry.Enabled
			}
			if retry.MaxRetries != nil {
				quickRetry.MaxRetries = uint32(min(*retry.MaxRetries, uint64(^uint32(0))))
			}
			if retry.BaseDelayMs != nil {
				quickRetry.BaseDelayMS = *retry.BaseDelayMs
			}
			if retry.Provider != nil && retry.Provider.MaxRetryDelayMs != nil {
				quickRetry.MaxRetryDelayMS = *retry.Provider.MaxRetryDelayMs
			}
		}
	}
	failoverPolicy := options.Failover
	if !options.FailoverConfigured && failoverPolicy == (core.ProviderFailoverPolicy{}) {
		failoverPolicy = core.DefaultProviderFailoverPolicy
		if retry := settingsValues.Retry; retry != nil && retry.Failover != nil {
			failover := retry.Failover
			if failover.Enabled != nil {
				failoverPolicy.Enabled = *failover.Enabled
			}
			if failover.MaxRetries != nil {
				failoverPolicy.MaxRetries = uint32(min(*failover.MaxRetries, uint64(^uint32(0))))
			}
			if failover.BaseDelayMs != nil {
				failoverPolicy.BaseDelayMS = *failover.BaseDelayMs
			}
			if failover.MaxDelayMs != nil {
				failoverPolicy.MaxDelayMS = *failover.MaxDelayMs
			}
		}
	}
	quotaPark := options.QuotaPark
	if !options.QuotaParkConfigured && quotaPark == (core.ProviderParkPolicy{}) {
		quotaPark = settings.GetProviderParkPolicy()
	}
	e.modelRegistryMu.RLock()
	registry := e.modelRegistry
	e.modelRegistryMu.RUnlock()
	candidateModel := model
	if options.PreflightModel != nil {
		candidateModel = *options.PreflightModel
	}
	candidates, err := resolveModelTurnCandidates(candidateModel, registry, e.modelSelectionPolicy(), options.Candidates)
	if err != nil {
		return TurnResult{Kind: AgentTurnFailed, Err: err.Error()}
	}
	preflightModel := model
	if options.PreflightModel != nil {
		preflightModel = *options.PreflightModel
	}
	if message := e.MissingCredentialMessage(preflightModel); message != nil {
		return TurnResult{Kind: AgentTurnFailed, Err: *message}
	}
	state := NewFailoverState(FailoverTarget{Provider: model.Provider, Model: model.ID}, nil)
	firstAttempt := options.Admission == FreshPrompt
	settle := func(message *agent.AssistantMessage) *agent.AssistantMessage {
		if reason := core.IncompleteReplyReason(message, options.Prompt.Kind == TurnPromptUser, model.ContextWindow); reason != "" {
			incomplete := core.IncompleteReplyFailure(*message, reason)
			return &incomplete
		}
		return message
	}
	attempt := func() (*agent.AssistantMessage, error) {
		if !firstAttempt {
			handles := e.BuiltHandles()
			if handles != nil && handles.TurnAgent != nil {
				DropTrailingAssistant(handles.TurnAgent)
			}
		}
		admitPrompt := firstAttempt
		firstAttempt = false
		for {
			var pending []types.ModelChangeEntry
			if changes := state.TakePendingModelChanges(); len(changes) > 0 {
				pending = append(pending, changes...)
			}
			once, err := options.RunOnce(admitPrompt, pending)
			if err != nil {
				return nil, err
			}
			switch once.Kind {
			case TurnOnceAborted:
				return &agent.AssistantMessage{StopReason: agent.StopReasonAborted}, nil
			case TurnOnceNone:
				return nil, fmt.Errorf("No response produced.")
			case TurnOnceQueued:
				return nil, QueuedDeliveryConsumed{}
			case TurnOnceMessage:
				if once.Assistant == nil {
					return nil, fmt.Errorf("turn runner returned no assistant message")
				}
				message := once.Assistant
				if options.ThresholdYielded == nil || !options.ThresholdYielded() {
					return settle(message), nil
				}
				if options.Aborted != nil && options.Aborted() {
					return &agent.AssistantMessage{StopReason: agent.StopReasonAborted}, nil
				}
				if options.PendingBoundary != nil && options.PendingBoundary() || options.SteeringPending != nil && options.SteeringPending() {
					return settle(message), nil
				}
				compact := options.RunAutoCompaction
				if compact == nil {
					compact = func(emit func(EngineEvent) bool) AutoCompactionRun { return e.RunAutoCompaction(ctx, emit) }
				}
				outcome := compact(options.Emit)
				if outcome == AutoCompactionCancelled || ctx.Err() != nil || options.Aborted != nil && options.Aborted() {
					return &agent.AssistantMessage{StopReason: agent.StopReasonAborted}, nil
				}
				if options.SteeringPending != nil && options.SteeringPending() {
					return settle(message), nil
				}
				admitPrompt = false
			default:
				return nil, fmt.Errorf("unsupported turn attempt result")
			}
		}
	}
	emitRetry := func(event core.AutoRetryEvent) {
		if options.OnRetryEvent != nil {
			options.OnRetryEvent(event)
		}
		value, eventErr := RetryEventToEngineEvent(event)
		if eventErr == nil && options.Emit != nil {
			options.Emit(value)
		}
	}
	authRecovery := core.AuthRecoveryCallback(func(message *agent.AssistantMessage) core.AuthRecovery {
		if err := e.RefreshRejectedRequestAuth(message.Provider); err != nil {
			return core.AuthRecovery{EndTurn: err.Error()}
		}
		return core.AuthRecovery{Retry: true}
	})
	result, err := e.RunWithProviderFailover(ctx, state, quickRetry, failoverPolicy,
		candidates, attempt, emitRetry, options.Emit,
		func(ctx context.Context, delay time.Duration) bool { return RetryDelay(ctx, delay) == nil },
		core.ProviderFailoverHooks{Park: e.QuotaParkCallback(quotaPark), AuthRecovery: authRecovery})
	if _, queued := err.(QueuedDeliveryConsumed); queued {
		return TurnResult{Kind: AgentTurnQueued}
	}
	return ClassifyTurnAttempt(TurnAttemptResult{Message: result, Err: err})
}

// ClassifyTurnAttempt selects the queue-facing result classification.
func ClassifyTurnAttempt(result TurnAttemptResult) TurnResult {
	if result.Aborted {
		return TurnResult{Kind: AgentTurnAborted}
	}
	if result.Err != nil {
		return TurnResult{Kind: AgentTurnFailed, Err: result.Err.Error(), Assistant: result.Message}
	}
	if result.Message == nil {
		return TurnResult{Kind: AgentTurnAborted}
	}
	var assistant *agent.AssistantMessage
	switch message := result.Message.(type) {
	case agent.AssistantMessage:
		assistant = &message
	case *agent.AssistantMessage:
		assistant = message
	}
	if assistant == nil {
		return TurnResult{Kind: AgentTurnSettled, Assistant: result.Message}
	}
	switch assistant.StopReason {
	case agent.StopReasonAborted:
		return TurnResult{Kind: AgentTurnAborted}
	case agent.StopReasonError:
		errorMessage := "Assistant response failed"
		if assistant.ErrorMessage != nil && *assistant.ErrorMessage != "" {
			errorMessage = *assistant.ErrorMessage
		}
		return TurnResult{Kind: AgentTurnFailed, Err: errorMessage, Assistant: result.Message}
	default:
		return TurnResult{Kind: AgentTurnSettled, Assistant: result.Message}
	}
}

// MissingCredentialMessage reports a provider login hint before a turn starts.
func (e *AgentSessionEngine) MissingCredentialMessage(model types.Model) *string {
	selection := e.modelSelection.Current()
	if e.config.FauxScript != nil || selection.APIKey != nil {
		return nil
	}
	resolution := e.ResolveRequestAuth(model)
	if resolution.Error != nil || resolution.APIKey != nil && *resolution.APIKey != "" {
		return nil
	}
	e.modelRegistryMu.RLock()
	registry := e.modelRegistry
	e.modelRegistryMu.RUnlock()
	if registry != nil && registry.HasConfiguredAuth(&model) {
		return nil
	}
	credential, hasCredential := e.requestAuthStore().GetAll().Credential(model.Provider)
	var message string
	if hasCredential && credential.Type == "oauth" {
		message = fmt.Sprintf("Authentication failed for %q. Credentials may have expired or network is unavailable.\n\nRun /login to update credentials.", model.Provider)
	} else {
		docs := core.DocsPath()
		message = fmt.Sprintf("No API key found for %s.\n\nUse /login to log into a provider via OAuth or API key. See:\n  %s\n  %s", model.Provider, filepath.Join(docs, "providers.md"), filepath.Join(docs, "models.md"))
	}
	return &message
}
