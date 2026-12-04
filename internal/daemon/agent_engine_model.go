package daemon

import "sync"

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

// EffectiveThinking returns the cached resolved level, if any.
func (s *ModelSelectionState) EffectiveThinking() (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.effectiveThinking == nil {
		return "", false
	}
	return *s.effectiveThinking, true
}
