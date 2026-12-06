package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// FailoverTarget identifies an alternative provider serving the same model.
type FailoverTarget struct {
	Provider string
	Model    string
	APIKey   string
}

type failoverPrimary struct {
	sessionModel types.Model
	targetModel  types.Model
	thinking     string
	restored     bool
}

// FailoverState preserves the primary target and advances through configured backups.
type FailoverState struct {
	mu                  sync.Mutex
	primary             FailoverTarget
	candidates          []FailoverTarget
	current             int
	primaryModel        *failoverPrimary
	pendingModelChanges []types.ModelChangeEntry
}

// NewFailoverState creates a retry rotation for the supplied candidate order.
func NewFailoverState(primary FailoverTarget, candidates []FailoverTarget) *FailoverState {
	return &FailoverState{primary: primary, candidates: append([]FailoverTarget(nil), candidates...)}
}

// CapturePrimary resets rotation to the live session target.
func (s *FailoverState) CapturePrimary(target FailoverTarget) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.primary = target
	s.current = 0
	if s.primaryModel != nil {
		s.primaryModel.restored = false
	}
}

// CapturePrimarySession snapshots the active model and thinking level before failover.
func (s *FailoverState) CapturePrimarySession(engine *AgentSessionEngine) error {
	model, err := engine.SessionModel()
	if err != nil {
		return err
	}
	target := model
	s.mu.Lock()
	target.Provider, target.ID = s.primary.Provider, s.primary.Model
	s.primaryModel = &failoverPrimary{sessionModel: model, targetModel: target, thinking: engine.EffectiveThinkingLevel()}
	s.mu.Unlock()
	return nil
}

// SwitchToBackup returns the next candidate, or false after exhaustion.
func (s *FailoverState) SwitchToBackup() (FailoverTarget, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current >= len(s.candidates) {
		return FailoverTarget{}, false
	}
	target := s.candidates[s.current]
	s.current++
	return target, true
}

// SwitchToBackupModel applies a provider backup to the live agent and records the model change.
func (s *FailoverState) SwitchToBackupModel(engine *AgentSessionEngine, model types.Model, emit func(EngineEvent) bool) error {
	s.mu.Lock()
	captured := s.primaryModel != nil
	s.mu.Unlock()
	if !captured {
		if err := s.CapturePrimarySession(engine); err != nil {
			return err
		}
	}
	s.mu.Lock()
	primary := *s.primaryModel
	s.mu.Unlock()
	thinking := types.ClampThinkingLevel(&model, types.ModelThinkingLevel(primary.thinking))
	engine.SetProviderTargetModel(&model)
	if err := applyFailoverModel(engine, model, thinking); err != nil {
		return err
	}
	return s.recordModelChange(engine, model, emit)
}

// RestorePrimary returns and resets to the original live target.
func (s *FailoverState) RestorePrimary() FailoverTarget {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current = 0
	return s.primary
}

// RestorePrimarySession restores the conversation model while leaving the backup route installed.
func (s *FailoverState) RestorePrimarySession(engine *AgentSessionEngine, emit func(EngineEvent) bool) error {
	s.mu.Lock()
	if s.primaryModel == nil || s.primaryModel.restored {
		s.mu.Unlock()
		return nil
	}
	primary := *s.primaryModel
	s.mu.Unlock()
	if err := applyFailoverModel(engine, primary.sessionModel, types.ModelThinkingLevel(primary.thinking)); err != nil {
		return err
	}
	if err := s.recordModelChange(engine, primary.sessionModel, emit); err != nil {
		return err
	}
	s.mu.Lock()
	if s.primaryModel != nil {
		s.primaryModel.restored = true
	}
	s.mu.Unlock()
	return nil
}

// SubscribePrimaryRestore restores the conversation model after the first successful assistant reply.
func (s *FailoverState) SubscribePrimaryRestore(engine *AgentSessionEngine, emit func(EngineEvent) bool) *agent.Subscription {
	handles := engine.BuiltHandles()
	if handles == nil || handles.TurnAgent == nil {
		return nil
	}
	return handles.TurnAgent.Subscribe(func(event agent.AgentEvent, _ agent.AbortSignal) error {
		if event.Kind != "messageEnd" || event.Message == nil || event.Message.RoleName() != "assistant" || event.Message.Assistant == nil || event.Message.Assistant.StopReason == agent.StopReasonError || event.Message.Assistant.StopReason == agent.StopReasonAborted {
			return nil
		}
		return s.RestorePrimarySession(engine, emit)
	})
}

// RestorePrimaryModel restores both the provider target and the primary conversation model.
func (s *FailoverState) RestorePrimaryModel(engine *AgentSessionEngine, emit func(EngineEvent) bool) error {
	s.mu.Lock()
	if s.primaryModel == nil {
		s.mu.Unlock()
		return nil
	}
	primary := *s.primaryModel
	wasRestored := primary.restored
	s.current = 0
	s.mu.Unlock()
	engine.SetProviderTargetModel(&primary.targetModel)
	if wasRestored {
		return nil
	}
	if err := applyFailoverModel(engine, primary.sessionModel, types.ModelThinkingLevel(primary.thinking)); err != nil {
		return err
	}
	if err := s.recordModelChange(engine, primary.sessionModel, emit); err != nil {
		return err
	}
	s.mu.Lock()
	if s.primaryModel != nil {
		s.primaryModel.restored = true
	}
	s.mu.Unlock()
	return nil
}

func applyFailoverModel(engine *AgentSessionEngine, model types.Model, thinking types.ModelThinkingLevel) error {
	handles := engine.BuiltHandles()
	if handles == nil || handles.TurnAgent == nil || handles.Session == nil {
		return errors.New("session agent is unavailable during model failover")
	}
	encoded, err := json.Marshal(model)
	if err != nil {
		return err
	}
	var agentModel agent.Model
	if err := json.Unmarshal(encoded, &agentModel); err != nil {
		return err
	}
	handles.TurnAgent.SetModelAndThinkingLevel(agentModel, agent.ThinkingLevel(thinking))
	handles.Session.UpdateModelFacts(&model)
	return nil
}

func (s *FailoverState) recordModelChange(engine *AgentSessionEngine, model types.Model, emit func(EngineEvent) bool) error {
	entry := types.ModelChangeEntry{Provider: model.Provider, ModelID: model.ID}
	handles := engine.BuiltHandles()
	if handles == nil || handles.Session == nil || handles.Session.Session == nil {
		return errors.New("session store is unavailable during model failover")
	}
	if _, err := handles.Session.Session.Session.AppendModelChange(model.Provider, model.ID); err != nil {
		return err
	}
	s.mu.Lock()
	s.pendingModelChanges = append(s.pendingModelChanges, entry)
	s.mu.Unlock()
	if emit != nil {
		event, err := EngineEventValue("model_change", entry)
		if err != nil {
			return err
		}
		if !emit(event) {
			return errors.New("model-change event was rejected")
		}
	}
	return nil
}

// TakePendingModelChanges returns model changes persisted during the active retry turn.
func (s *FailoverState) TakePendingModelChanges() []types.ModelChangeEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	changes := append([]types.ModelChangeEntry(nil), s.pendingModelChanges...)
	s.pendingModelChanges = nil
	return changes
}

// RunWithProviderFailover wraps a turn with backup switching and primary restoration.
func (e *AgentSessionEngine) RunWithProviderFailover(ctx context.Context, state *FailoverState, quick core.ProviderRetryPolicy, policy core.ProviderFailoverPolicy, candidates []types.Model, attempt func() (*agent.AssistantMessage, error), emitRetry func(core.AutoRetryEvent), emitEngineEvent func(EngineEvent) bool, wait func(context.Context, time.Duration) bool, hooks ...core.ProviderFailoverHooks) (*agent.AssistantMessage, error) {
	if err := state.CapturePrimarySession(e); err != nil {
		return nil, err
	}
	model, err := e.SessionModel()
	if err != nil {
		return nil, err
	}
	var subscription *agent.Subscription
	var switchAttempted bool
	targets := make([]agent.Model, 0, len(candidates))
	models := make(map[[2]string]types.Model, len(candidates))
	for _, candidate := range candidates {
		targets = append(targets, agent.Model{Provider: candidate.Provider, ID: candidate.ID})
		models[[2]string{candidate.Provider, candidate.ID}] = candidate
	}
	switchTo := func(candidate agent.Model) error {
		backup := models[[2]string{candidate.Provider, candidate.ID}]
		switchAttempted = true
		if err := state.SwitchToBackupModel(e, backup, emitEngineEvent); err != nil {
			return err
		}
		if subscription == nil {
			subscription = state.SubscribePrimaryRestore(e, emitEngineEvent)
		}
		return nil
	}
	restore := func() (*string, error) {
		if err := state.RestorePrimaryModel(e, emitEngineEvent); err != nil {
			return nil, err
		}
		state.mu.Lock()
		name := state.primaryModel.targetModel.Provider + "/" + state.primaryModel.targetModel.ID
		state.mu.Unlock()
		return &name, nil
	}
	message, err := core.RunTurnWithProviderFailover(ctx, quick, policy, targets, model.ContextWindow, attempt, emitRetry, wait, switchTo, restore, hooks...)
	if subscription != nil {
		subscription.Unsubscribe()
	}
	if err != nil && switchAttempted {
		if _, restoreErr := restore(); restoreErr != nil {
			err = errors.Join(err, restoreErr)
		}
	}
	return message, err
}

// Exhausted indicates all backup providers have been tried.
func (s *FailoverState) Exhausted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current >= len(s.candidates)
}
