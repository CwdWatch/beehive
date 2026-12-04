package core

import "fmt"

func (s *AgentCronJobStore) SessionHeartbeats() ([]AgentCronJob, error) {
	jobs, e := s.List()
	if e != nil {
		return nil, e
	}
	out := []AgentCronJob{}
	for _, j := range jobs {
		if IsHeartbeatCronJob(j) {
			out = append(out, j)
		}
	}
	return out, nil
}
func (s *AgentCronJobStore) GetHeartbeat(session string) *AgentCronJob {
	jobs, e := s.SessionHeartbeats()
	if e != nil {
		return nil
	}
	for i := range jobs {
		if jobs[i].ActiveSessionID == session {
			return &jobs[i]
		}
	}
	return nil
}
func (s *AgentCronJobStore) ManageHeartbeat(session string, action HeartbeatManagementAction, now uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.load(); e != nil {
		return e
	}
	for i := range s.jobs {
		j := &s.jobs[i]
		if j.ActiveSessionID != session || !IsHeartbeatCronJob(*j) {
			continue
		}
		switch action {
		case HeartbeatManagementPause:
			j.Status = JobStatusPaused
		case HeartbeatManagementResume:
			j.Status = JobStatusActive
		case HeartbeatManagementStop:
			j.Status = JobStatusCancelled
		default:
			return fmt.Errorf("unknown heartbeat action")
		}
		j.UpdatedAt = fmt.Sprint(now)
	}
	return s.save()
}
