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
	return &ModelSelectionState{initial: selection, current: selection}
}

// Current returns the active selection snapshot.
func (s *ModelSelectionState) Current() EngineModelSelection {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current
}

// Configure replaces explicitly supplied fields; omitted values retain current configuration.
func (s *ModelSelectionState) Configure(update EngineModelSelection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if update.Provider != nil {
		s.current.Provider = update.Provider
	}
	if update.Model != nil {
		s.current.Model = update.Model
	}
	if update.APIKey != nil {
		s.current.APIKey = update.APIKey
	}
	if update.Thinking != nil {
		s.current.Thinking = update.Thinking
		s.effectiveThinking = nil
	}
}

// Restore resets to the create-time fallback and invalidates model-specific thinking resolution.
func (s *ModelSelectionState) Restore() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current = s.initial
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
