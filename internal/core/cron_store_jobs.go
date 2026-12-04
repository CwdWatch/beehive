package core

import (
	"crypto/rand"
	"fmt"
	"time"
)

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
	nextText := IsoFromMillis(next)
	createdText := IsoFromMillis(now)
	rawID := make([]byte, 16)
	if _, idErr := rand.Read(rawID); idErr != nil {
		return AgentCronJob{}, fmt.Errorf("create cron job id: %w", idErr)
	}
	rawID[6] = rawID[6]&0x0f | 0x40
	rawID[8] = rawID[8]&0x3f | 0x80
	id := fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", rawID[0:4], rawID[4:6], rawID[6:8], rawID[8:10], rawID[10:16])
	src := input.Source
	j := AgentCronJob{ID: id, Status: JobStatusActive, Source: src, DeliveryMode: input.DeliveryMode, ActiveSessionID: input.ActiveSessionID, SessionID: input.SessionID, SessionFile: input.SessionFile, Cwd: input.Cwd, Label: input.Label, Prompt: input.Prompt, Schedule: sch, CreatedAt: createdText, UpdatedAt: createdText, NextRunAt: &nextText}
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

func (s *AgentCronJobStore) Due(now uint64) ([]AgentCronJob, error) {
	jobs, e := s.List()
	if e != nil {
		return nil, e
	}
	out := []AgentCronJob{}
	for _, j := range jobs {
		if j.Status == JobStatusActive && j.NextRunAt != nil {
			if t, ok := parseISOTime(*j.NextRunAt); ok && uint64(t.UnixMilli()) <= now {
				out = append(out, j)
			}
		}
	}
	return out, nil
}
func parseISOTime(v string) (time.Time, bool) {
	t, e := time.Parse(time.RFC3339Nano, v)
	return t, e == nil
}
func (s *AgentCronJobStore) CancelJobsForSession(filter CancelJobsFilter, now uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.load(); e != nil {
		return e
	}
	for i := range s.jobs {
		j := &s.jobs[i]
		if filter.ActiveSessionID != nil && j.ActiveSessionID != *filter.ActiveSessionID {
			continue
		}
		if filter.SessionID != nil && j.SessionID != *filter.SessionID {
			continue
		}
		if filter.SessionFile != nil && j.SessionFile != *filter.SessionFile {
			continue
		}
		j.Status = JobStatusCancelled
		j.UpdatedAt = IsoFromMillis(now)
	}
	return s.save()
}
func (s *AgentCronJobStore) DeferNextRun(id string, until uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.load(); e != nil {
		return e
	}
	for i := range s.jobs {
		j := &s.jobs[i]
		if j.ID == id {
			v := IsoFromMillis(until)
			j.NextRunAt = &v
			j.UpdatedAt = IsoFromMillis(NowMillis())
			return s.save()
		}
	}
	return nil
}
