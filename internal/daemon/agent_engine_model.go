package daemon

import (
	"errors"
	"sync"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// EngineModelSelection is the provider/model choice established at create time.
type EngineModelSelection struct {
	Provider *string `json:"provider,omitempty"`
	Model    *string `json:"model,omitempty"`
	APIKey   *string `json:"apiKey,omitempty"`
	Thinking *string `json:"thinking,omitempty"`
}

// ModelSelectionState keeps immutable create-time defaults separate from live changes.
type ModelSelectionState struct {
	mu                sync.RWMutex
	initial           EngineModelSelection
	current           EngineModelSelection
	effectiveThinking *string
}

// NewModelSelectionState initializes both current and restore-fallback selection.
func NewModelSelectionState(selection EngineModelSelection) *ModelSelectionState {
	copy := cloneModelSelection(selection)
	return &ModelSelectionState{initial: copy, current: cloneModelSelection(copy)}
}

func cloneModelSelection(value EngineModelSelection) EngineModelSelection {
	clone := func(p *string) *string {
		if p == nil {
			return nil
		}
		v := *p
		return &v
	}
	return EngineModelSelection{Provider: clone(value.Provider), Model: clone(value.Model), APIKey: clone(value.APIKey), Thinking: clone(value.Thinking)}
}

// Current returns the active selection snapshot.
func (s *ModelSelectionState) Current() EngineModelSelection {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneModelSelection(s.current)
}

// Configure replaces explicitly supplied fields; omitted values retain current configuration.
func (s *ModelSelectionState) Configure(update EngineModelSelection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	mergeModelSelection(&s.current, update)
	if update.Thinking != nil {
		s.effectiveThinking = nil
	}
}

// ConfigureCreate merges the create-time flags and makes them the new fallback.
func (s *ModelSelectionState) ConfigureCreate(update EngineModelSelection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	mergeModelSelection(&s.current, update)
	s.initial = cloneModelSelection(s.current)
	s.effectiveThinking = nil
}

// Initial returns the immutable fallback model selection.
func (s *ModelSelectionState) Initial() EngineModelSelection {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneModelSelection(s.initial)
}

func mergeModelSelection(current *EngineModelSelection, update EngineModelSelection) {
	clone := func(p *string) *string {
		if p == nil {
			return nil
		}
		v := *p
		return &v
	}
	if update.Provider != nil {
		current.Provider = clone(update.Provider)
	}
	if update.Model != nil {
		current.Model = clone(update.Model)
	}
	if update.APIKey != nil {
		current.APIKey = clone(update.APIKey)
	}
	if update.Thinking != nil {
		current.Thinking = clone(update.Thinking)
	}
}

// Restore resets to the create-time fallback and invalidates model-specific thinking resolution.
func (s *ModelSelectionState) Restore() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current = cloneModelSelection(s.initial)
	s.effectiveThinking = nil
}

// CacheEffectiveThinking stores the resolved, model-clamped level.
func (s *ModelSelectionState) CacheEffectiveThinking(level string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.effectiveThinking = &level
}

// InvalidateEffectiveThinking drops a model-specific resolution after scope changes.
func (s *ModelSelectionState) InvalidateEffectiveThinking() {
	s.mu.Lock()
	s.effectiveThinking = nil
	s.mu.Unlock()
}

// EffectiveThinking returns the cached resolved level, if any.
func (s *ModelSelectionState) EffectiveThinking() (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.effectiveThinking == nil {
		return "", false
	}
	return *s.effectiveThinking, true
}

// ResolveModel chooses the explicit model, provider default, or preferred registry default.
func (e *AgentSessionEngine) ResolveModel() (types.Model, error) {
	e.modelRegistryMu.RLock()
	registry := e.modelRegistry
	e.modelRegistryMu.RUnlock()
	if registry == nil {
		return types.Model{}, errors.New("model registry is not configured")
	}
	all := registry.GetAll()
	selection := e.modelSelection.Current()
	if selection.Model == nil && selection.Provider == nil {
		if scope := e.StartupScope(); scope != nil && len(scope.ScopedModels) > 0 && !scope.IsContinuing {
			settings := core.NewSettingsManager(core.NewFileSettingsStorage(e.config.CWD, e.config.AgentDir))
			provider, modelID := settings.GetDefaultProvider(), settings.GetDefaultModel()
			if provider != nil && modelID != nil {
				for _, scoped := range scope.ScopedModels {
					if scoped.Model.Provider == *provider && scoped.Model.ID == *modelID {
						return scoped.Model, nil
					}
				}
			}
			return scope.ScopedModels[0].Model, nil
		}
	}
	var selected *types.Model
	if selection.Provider != nil && selection.Model != nil {
		selected = core.FindExactModelReferenceMatch(*selection.Provider+"/"+*selection.Model, all)
	} else if selection.Model != nil {
		selected = core.FindExactModelReferenceMatch(*selection.Model, all)
	} else if selection.Provider != nil {
		if id := core.DefaultModelPerProvider(*selection.Provider); id != nil {
			selected = core.FindExactModelReferenceMatch(*selection.Provider+"/"+*id, all)
		}
		if selected == nil {
			fallbackID := ""
			if id := core.DefaultModelPerProvider(*selection.Provider); id != nil {
				fallbackID = *id
			}
			selected = core.BuildFallbackModel(*selection.Provider, fallbackID, all)
		}
	} else {
		available := make([]types.Model, 0, len(all))
		for i := range all {
			if registry.HasConfiguredAuth(&all[i]) {
				available = append(available, all[i])
			}
		}
		settings := core.NewSettingsManager(core.NewFileSettingsStorage(e.config.CWD, e.config.AgentDir))
		provider, modelID := settings.GetDefaultProvider(), settings.GetDefaultModel()
		if provider != nil && modelID != nil {
			for i := range available {
				if available[i].Provider == *provider && available[i].ID == *modelID {
					selected = &available[i]
					break
				}
			}
			if selected == nil {
				selected = core.BuildFallbackModel(*provider, *modelID, available)
			}
		}
		if selected == nil {
			selected = core.FindPreferredDefaultModel(available)
		}
		if selected == nil && len(available) > 0 {
			selected = &available[0]
		}
		if selected == nil && len(all) > 0 {
			selected = &all[0]
		}
	}
	if selected == nil {
		return types.Model{}, errors.New("no configured model is available")
	}
	return *selected, nil
}

// SupportedThinkingLevels lists model-supported reasoning levels in stable policy order.
func (e *AgentSessionEngine) SupportedThinkingLevels() []string {
	model, err := e.ResolveModel()
	if err != nil || !model.Reasoning {
		return nil
	}
	order := []types.ModelThinkingLevel{types.ThinkingLevelOff, types.ThinkingLevelMinimal, types.ThinkingLevelLow, types.ThinkingLevelMedium, types.ThinkingLevelHigh, types.ThinkingLevelXhigh, types.ThinkingLevelMax}
	levels := make([]string, 0, len(model.ThinkingLevelMap))
	for _, level := range order {
		if _, ok := model.ThinkingLevelMap[level]; ok {
			levels = append(levels, level.WireName())
		}
	}
	return levels
}

// EffectiveThinkingLevel clamps the explicit level to model support and caches the result.
func (e *AgentSessionEngine) EffectiveThinkingLevel() string {
	if level, ok := e.modelSelection.EffectiveThinking(); ok {
		return level
	}
	selection := e.modelSelection.Current()
	requested := "off"
	if selection.Thinking != nil {
		requested = *selection.Thinking
	}
	model, err := e.ResolveModel()
	if err == nil && model.Reasoning {
		if _, ok := model.ThinkingLevelMap[types.ModelThinkingLevel(requested)]; ok {
			e.modelSelection.CacheEffectiveThinking(requested)
			return requested
		}
		for _, level := range []types.ModelThinkingLevel{types.ThinkingLevelMedium, types.ThinkingLevelLow, types.ThinkingLevelOff} {
			if _, ok := model.ThinkingLevelMap[level]; ok {
				value := level.WireName()
				e.modelSelection.CacheEffectiveThinking(value)
				return value
			}
		}
	}
	e.modelSelection.CacheEffectiveThinking("off")
	return "off"
}

// SwitchThinkingLevel changes the requested level; the next provider turn uses its clamped value.
func (e *AgentSessionEngine) SwitchThinkingLevel(level string) bool {
	if level == "" {
		return false
	}
	e.modelSelection.Configure(EngineModelSelection{Thinking: &level})
	effective := e.EffectiveThinkingLevel()
	if model, err := e.ResolveModel(); err == nil {
		e.modelRegistryMu.RLock()
		apply := e.modelApply
		e.modelRegistryMu.RUnlock()
		if apply != nil {
			_ = apply(model, effective)
		}
	}
	return true
}
