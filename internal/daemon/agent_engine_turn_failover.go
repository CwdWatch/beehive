package daemon

import "sync"

// FailoverTarget identifies an alternative provider serving the same model.
type FailoverTarget struct {
	Provider string
	Model    string
	APIKey   string
}

// FailoverState preserves the primary target and advances through configured backups.
type FailoverState struct {
	mu         sync.Mutex
	primary    FailoverTarget
	candidates []FailoverTarget
	current    int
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

// RestorePrimary returns and resets to the original live target.
func (s *FailoverState) RestorePrimary() FailoverTarget {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current = 0
	return s.primary
}

// Exhausted indicates all backup providers have been tried.
func (s *FailoverState) Exhausted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current >= len(s.candidates)
}
