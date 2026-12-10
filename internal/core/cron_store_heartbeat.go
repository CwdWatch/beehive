package core

import (
	"fmt"
	"strings"
)

func (s *AgentCronJobStore) SessionHeartbeats(activeSessionID string) []AgentCronJob {
	jobs := s.readJobs()
	result := make([]AgentCronJob, 0)
	for _, job := range jobs {
		if job.ActiveSessionID == activeSessionID && job.Source != nil && *job.Source == "heartbeat" && (job.Status == JobStatusActive || job.Status == JobStatusPaused) {
			result = append(result, job)
		}
	}
	return result
}
func (s *AgentCronJobStore) GetHeartbeat(activeSessionID string) *AgentCronJob {
	var latest *AgentCronJob
	var latestUpdate uint64
	for _, job := range s.SessionHeartbeats(activeSessionID) {
		updated, _ := parseISOMillis(job.UpdatedAt)
		if latest == nil || updated >= latestUpdate {
			copy := job
			latest = &copy
			latestUpdate = updated
		}
	}
	return latest
}
func (s *AgentCronJobStore) singleHeartbeat(activeSessionID string) (*AgentCronJob, error) {
	all, err := s.readJobsChecked()
	if err != nil {
		return nil, err
	}
	jobs := make([]AgentCronJob, 0)
	for _, job := range all {
		if job.ActiveSessionID == activeSessionID && job.Source != nil && *job.Source == "heartbeat" && (job.Status == JobStatusActive || job.Status == JobStatusPaused) {
			jobs = append(jobs, job)
		}
	}
	if len(jobs) > 1 {
		return nil, fmt.Errorf("Multiple heartbeats: select one in /heartbeats.")
	}
	if len(jobs) == 0 {
		return nil, nil
	}
	job := jobs[0]
	return &job, nil
}
func sameCronSchedule(left, right AgentCronSchedule) bool {
	if left.Kind != right.Kind || left.Expression != right.Expression {
		return false
	}
	if left.IntervalMs == nil || right.IntervalMs == nil {
		return left.IntervalMs == nil && right.IntervalMs == nil
	}
	return *left.IntervalMs == *right.IntervalMs
}

func (s *AgentCronJobStore) CreateHeartbeat(input CreateAgentCronJobInput) (AgentCronJob, error) {
	delivery := input.DeliveryMode
	if delivery == nil {
		delivery = new(DefaultHeartbeatDeliveryMode)
	}
	return s.insertJob(input, newCronJob{Source: "heartbeat", DeliveryMode: delivery, EmptyPromptError: "Heartbeat instruction cannot be empty", NotRecurringError: "Heartbeat schedule must be recurring"})
}
func (s *AgentCronJobStore) PauseHeartbeat(activeSessionID string, now uint64) (*AgentCronJob, error) {
	current, err := s.singleHeartbeat(activeSessionID)
	if err != nil || current == nil {
		return nil, err
	}
	nowISO := IsoFromMillis(now)
	jobs := s.readJobs()
	var paused *AgentCronJob
	for i := range jobs {
		if jobs[i].ID != current.ID {
			continue
		}
		jobs[i].Status = JobStatusPaused
		jobs[i].NextRunAt = nil
		jobs[i].UpdatedAt = nowISO
		copy := jobs[i]
		paused = &copy
		break
	}
	if err = s.writeJobs(jobs); err != nil {
		return nil, err
	}
	return paused, nil
}
func (s *AgentCronJobStore) ResumeHeartbeat(activeSessionID string, now uint64) (*AgentCronJob, error) {
	current, err := s.singleHeartbeat(activeSessionID)
	if err != nil || current == nil {
		return nil, err
	}
	next, err := NextRunAtForSchedule(current.Schedule, now)
	if err != nil {
		return nil, err
	}
	if next == nil {
		return nil, fmt.Errorf("Heartbeat schedule must be recurring")
	}
	nowISO := IsoFromMillis(now)
	jobs := s.readJobs()
	var resumed *AgentCronJob
	for i := range jobs {
		if jobs[i].ID != current.ID {
			continue
		}
		jobs[i].Status = JobStatusActive
		jobs[i].NextRunAt = stringPtr(IsoFromMillis(*next))
		jobs[i].UpdatedAt = nowISO
		copy := jobs[i]
		resumed = &copy
		break
	}
	if err = s.writeJobs(jobs); err != nil {
		return nil, err
	}
	return resumed, nil
}
func (s *AgentCronJobStore) ClearHeartbeat(activeSessionID string, now uint64) (*AgentCronJob, error) {
	current, err := s.singleHeartbeat(activeSessionID)
	if err != nil || current == nil {
		return nil, err
	}
	nowISO := IsoFromMillis(now)
	jobs := s.readJobs()
	var cleared *AgentCronJob
	for i := range jobs {
		if jobs[i].ID != current.ID {
			continue
		}
		jobs[i].Status = JobStatusCancelled
		jobs[i].NextRunAt = nil
		jobs[i].UpdatedAt = nowISO
		copy := jobs[i]
		cleared = &copy
		break
	}
	if err = s.writeJobs(jobs); err != nil {
		return nil, err
	}
	return cleared, nil
}

// ValidateHeartbeatEdit validates an edit before a queued fire is withdrawn.
func ValidateHeartbeatEdit(edit HeartbeatEdit, now uint64) (AgentCronSchedule, uint64, error) {
	if strings.TrimSpace(edit.Prompt) == "" {
		return AgentCronSchedule{}, 0, fmt.Errorf("Heartbeat instruction cannot be empty")
	}
	schedule, nextRunAt, err := ParseAgentCronSchedule(edit.ScheduleText, now)
	if err != nil {
		return AgentCronSchedule{}, 0, err
	}
	if schedule.Kind == ScheduleKindOnce {
		return AgentCronSchedule{}, 0, fmt.Errorf("Heartbeat schedule must be recurring")
	}
	return schedule, nextRunAt, nil
}

func (s *AgentCronJobStore) EditHeartbeat(activeSessionID, id string, edit HeartbeatEdit, now uint64) (*AgentCronJob, error) {
	prompt := strings.TrimSpace(edit.Prompt)
	schedule, nextRunAt, err := ValidateHeartbeatEdit(edit, now)
	if err != nil {
		return nil, err
	}
	nowISO := IsoFromMillis(now)
	var updated *AgentCronJob
	_, err = s.mutateStates(func(state *CronJobsState) []AgentCronDispatch {
		for i := range state.Jobs {
			job := &state.Jobs[i]
			if job.ID != id || job.ActiveSessionID != activeSessionID || !IsHeartbeatCronJob(*job) || job.Status == JobStatusCancelled || job.Status == JobStatusCompleted {
				continue
			}
			job.Prompt = prompt
			job.Label = normalizeCronLabel(edit.Label)
			job.DeliveryMode = new(edit.DeliveryMode)
			if !sameCronSchedule(job.Schedule, schedule) {
				job.Schedule = schedule
				if job.Status == JobStatusActive {
					job.NextRunAt = stringPtr(IsoFromMillis(nextRunAt))
				} else {
					job.NextRunAt = nil
				}
			}
			job.UpdatedAt = nowISO
			copy := *job
			updated = &copy
			break
		}
		return nil
	})
	return updated, err
}
func (s *AgentCronJobStore) ManageHeartbeat(activeSessionID, id string, action HeartbeatManagementAction, now uint64) (*AgentCronJob, error) {
	if action != HeartbeatManagementPause && action != HeartbeatManagementResume && action != HeartbeatManagementStop {
		return nil, fmt.Errorf("unknown heartbeat action")
	}
	jobs, err := s.readJobsChecked()
	if err != nil {
		return nil, err
	}
	nowISO := IsoFromMillis(now)
	var updated *AgentCronJob
	for i := range jobs {
		job := &jobs[i]
		if job.ID != id || job.ActiveSessionID != activeSessionID || !IsHeartbeatCronJob(*job) || job.Status == JobStatusCancelled || job.Status == JobStatusCompleted {
			continue
		}
		switch action {
		case HeartbeatManagementPause:
			job.Status = JobStatusPaused
			job.NextRunAt = nil
		case HeartbeatManagementStop:
			job.Status = JobStatusCancelled
			job.NextRunAt = nil
		case HeartbeatManagementResume:
			job.Status = JobStatusActive
		}
		job.UpdatedAt = nowISO
		copy := *job
		updated = &copy
		break
	}
	if updated == nil {
		return nil, nil
	}
	if action == HeartbeatManagementResume {
		next, err := NextRunAtForSchedule(updated.Schedule, now)
		if err != nil {
			return nil, err
		}
		if next == nil {
			return nil, fmt.Errorf("Heartbeat schedule must be recurring")
		}
		updated.NextRunAt = stringPtr(IsoFromMillis(*next))
		for i := range jobs {
			if jobs[i].ID == updated.ID {
				jobs[i] = *updated
				break
			}
		}
	}
	if err := s.writeJobs(jobs); err != nil {
		return nil, err
	}
	return updated, nil
}
