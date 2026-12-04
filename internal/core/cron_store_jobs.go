package core

import "fmt"

// Create inserts a scheduled job using the parsed schedule and persists it atomically.
func (s *AgentCronJobStore) Create(input CreateAgentCronJobInput) (AgentCronJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.load(); e != nil {
		return AgentCronJob{}, e
	}
	if input.Prompt == "" {
		return AgentCronJob{}, fmt.Errorf("Cron job prompt cannot be empty")
	}
	now := NowMillis()
	if input.Now != nil {
		now = *input.Now
	}
	sch, next, e := ParseAgentCronSchedule(input.ScheduleText, now)
	if e != nil {
		return AgentCronJob{}, e
	}
	nextText := fmt.Sprint(next)
	src := input.Source
	j := AgentCronJob{ID: fmt.Sprintf("%d", now), Status: JobStatusActive, Source: src, DeliveryMode: input.DeliveryMode, ActiveSessionID: input.ActiveSessionID, SessionID: input.SessionID, SessionFile: input.SessionFile, Cwd: input.Cwd, Label: input.Label, Prompt: input.Prompt, Schedule: sch, CreatedAt: fmt.Sprint(now), UpdatedAt: fmt.Sprint(now), NextRunAt: &nextText}
	s.jobs = append(s.jobs, j)
	if e = s.save(); e != nil {
		return AgentCronJob{}, e
	}
	return j, nil
}
func (s *AgentCronJobStore) Cancel(id string, now uint64) (*AgentCronJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.load(); e != nil {
		return nil, e
	}
	for i := range s.jobs {
		if s.jobs[i].ID == id {
			s.jobs[i].Status = JobStatusCancelled
			s.jobs[i].UpdatedAt = fmt.Sprint(now)
			if e := s.save(); e != nil {
				return nil, e
			}
			return &s.jobs[i], nil
		}
	}
	return nil, nil
}
