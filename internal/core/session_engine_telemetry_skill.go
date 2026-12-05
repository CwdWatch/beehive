package core

import "github.com/csmoke66/beehive/internal/telemetry"

// NoteSkillUsed increments the privacy-safe skill-use count for the final session event.
func (s *SessionTelemetry) NoteSkillUsed() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.State == nil {
		s.State = make(map[string]any)
	}
	count, _ := s.State["skill_use_count"].(uint64)
	s.State["skill_use_count"] = saturatingAdd(count, 1)
	s.mu.Unlock()
}

// NoteFeatureOutcome counts one feature outcome for the final session event.
func (s *SessionTelemetry) NoteFeatureOutcome(feature, outcome string) {
	key, ok := telemetry.FeatureOutcomeKey(feature, outcome)
	if s == nil || !ok {
		return
	}
	s.mu.Lock()
	if s.State == nil {
		s.State = make(map[string]any)
	}
	count, _ := s.State[key].(uint64)
	s.State[key] = saturatingAdd(count, 1)
	s.mu.Unlock()
}
