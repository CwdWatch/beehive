package daemon

import "sync"

// ChildRecord is the supervisor's durable identity and lifecycle snapshot for a child.
type ChildRecord struct {
	ChildID         string
	ActiveSessionID string
	SessionID       *string
	SessionFile     *string
	SessionName     string
	State           RunState
	Retirement      Retirement
}

// SupervisorChildSessions tracks live children in creation order and supports durable selectors.
type SupervisorChildSessions struct {
	mu      sync.RWMutex
	records map[string]*ChildRecord
	order   []string
}

func NewSupervisorChildSessions() *SupervisorChildSessions {
	return &SupervisorChildSessions{records: map[string]*ChildRecord{}}
}
func (s *SupervisorChildSessions) Register(record ChildRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.records[record.ChildID]; !ok {
		s.order = append(s.order, record.ChildID)
	}
	copy := record
	s.records[record.ChildID] = &copy
}
func (s *SupervisorChildSessions) Remove(childID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.records[childID]; !ok {
		return false
	}
	delete(s.records, childID)
	for i, id := range s.order {
		if id == childID {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
	return true
}
func (s *SupervisorChildSessions) Find(target string) *ChildRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if record := s.records[target]; record != nil {
		return record
	}
	for _, record := range s.records {
		if record.ActiveSessionID == target || record.SessionID != nil && *record.SessionID == target {
			return record
		}
	}
	return nil
}
func (s *SupervisorChildSessions) List() []ChildRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows := make([]ChildRecord, 0, len(s.order))
	for _, id := range s.order {
		if record := s.records[id]; record != nil {
			rows = append(rows, *record)
		}
	}
	return rows
}
func (s *SupervisorChildSessions) Cancel(childID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	record := s.records[childID]
	if record == nil || !record.State.IsRunning() {
		return false
	}
	return record.State.Apply(RunEvent{Kind: "cancel"})
}
