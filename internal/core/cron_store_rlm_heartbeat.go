package core

import "fmt"

func (s *AgentCronJobStore) ListRlmHeartbeats(session string) ([]AgentCronJob, error) {
	jobs, e := s.List()
	if e != nil {
		return nil, e
	}
	out := []AgentCronJob{}
	for _, j := range jobs {
		if j.Source != nil && *j.Source == "rlm_heartbeat" && (session == "" || j.ActiveSessionID == session) {
			out = append(out, j)
		}
	}
	return out, nil
}
func (s *AgentCronJobStore) DeleteRlmHeartbeats(session string, now uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.load(); e != nil {
		return e
	}
	for i := range s.jobs {
		j := &s.jobs[i]
		if j.ActiveSessionID == session && j.Source != nil && *j.Source == "rlm_heartbeat" {
			j.Status = JobStatusCancelled
			j.UpdatedAt = fmt.Sprint(now)
		}
	}
	return s.save()
}
