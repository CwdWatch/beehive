package core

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
