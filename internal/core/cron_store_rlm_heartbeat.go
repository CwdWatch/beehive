package core

import (
	"fmt"
	"sort"
	"strings"
)

func (s *AgentCronJobStore) ListRlmHeartbeats(activeSessionID string, includeInactive bool) ([]AgentCronJob, error) {
	jobs := s.readJobs()
	result := make([]AgentCronJob, 0)
	for _, job := range jobs {
		if job.ActiveSessionID != activeSessionID || job.Source == nil || *job.Source != "rlm_heartbeat" {
			continue
		}
		if !includeInactive && job.Status != JobStatusActive && job.Status != JobStatusPaused {
			continue
		}
		result = append(result, job)
	}
	sort.SliceStable(result, func(i, j int) bool { return compareOptionalISO(result[i].NextRunAt, result[j].NextRunAt) < 0 })
	return result, nil
}
func (s *AgentCronJobStore) CreateRlmHeartbeat(input CreateAgentCronJobInput) (AgentCronJob, error) {
	delivery := input.DeliveryMode
	if delivery == nil {
		delivery = deliveryModePtr(DefaultHeartbeatDeliveryMode)
	}
	return s.insertJob(input, newCronJob{Source: "rlm_heartbeat", DeliveryMode: delivery, EmptyPromptError: "RLM heartbeat instruction cannot be empty", NotRecurringError: "RLM heartbeat schedule must be recurring"})
}
func (s *AgentCronJobStore) UpdateRlmHeartbeat(activeSessionID, id string, update RlmHeartbeatUpdate) (*AgentCronJob, error) {
	now := NowMillis()
	if update.Now != nil {
		now = *update.Now
	}
	nowISO := IsoFromMillis(now)
	var updated *AgentCronJob
	matched := false
	jobs := s.readJobs()
	for i := range jobs {
		job := jobs[i]
		if job.ID != id || job.ActiveSessionID != activeSessionID || job.Source == nil || *job.Source != "rlm_heartbeat" {
			continue
		}
		matched = true
		if job.Status == JobStatusCancelled || job.Status == JobStatusCompleted {
			continue
		}
		next := job
		if update.Label != nil {
			next.Label = normalizeCronLabel(update.Label)
		}
		if update.DeliveryMode != nil {
			next.DeliveryMode = update.DeliveryMode
		}
		if update.Prompt != nil {
			prompt := strings.TrimSpace(*update.Prompt)
			if prompt == "" {
				continue
			}
			next.Prompt = prompt
		}
		if update.ScheduleText != nil {
			schedule, nextAt, err := ParseAgentCronSchedule(*update.ScheduleText, now)
			if err != nil || schedule.Kind == ScheduleKindOnce {
				continue
			}
			next.Schedule = schedule
			if next.Status == JobStatusPaused {
				next.NextRunAt = nil
			} else {
				next.NextRunAt = stringPtr(IsoFromMillis(nextAt))
			}
		}
		if update.Status != nil {
			switch *update.Status {
			case RlmHeartbeatPause:
				next.Status = JobStatusPaused
				next.NextRunAt = nil
			case RlmHeartbeatResume:
				next.Status = JobStatusActive
				nextAt, err := NextRunAtForSchedule(next.Schedule, now)
				if err == nil && nextAt != nil {
					next.NextRunAt = stringPtr(IsoFromMillis(*nextAt))
				} else {
					next.NextRunAt = nil
				}
			default:
				continue
			}
		}
		next.UpdatedAt = nowISO
		jobs[i] = next
		copy := next
		updated = &copy
		break
	}
	if matched && updated == nil {
		return nil, fmt.Errorf("RLM heartbeat update rejected (empty instruction or non-recurring schedule)")
	}
	if !matched {
		return nil, nil
	}
	if err := s.writeJobs(jobs); err != nil {
		return nil, err
	}
	return updated, nil
}
func (s *AgentCronJobStore) DeleteRlmHeartbeat(activeSessionID, id string, now uint64) (*AgentCronJob, error) {
	nowISO := IsoFromMillis(now)
	jobs := s.readJobs()
	var deleted *AgentCronJob
	for i := range jobs {
		job := &jobs[i]
		if job.ID != id || job.ActiveSessionID != activeSessionID || job.Source == nil || *job.Source != "rlm_heartbeat" {
			continue
		}
		job.Status = JobStatusCancelled
		job.NextRunAt = nil
		job.UpdatedAt = nowISO
		copy := *job
		deleted = &copy
		break
	}
	if deleted != nil {
		if err := s.writeJobs(jobs); err != nil {
			return nil, err
		}
	}
	return deleted, nil
}
func (s *AgentCronJobStore) CancelRlmHeartbeatsForSession(activeSessionID string, now uint64) ([]AgentCronJob, error) {
	nowISO := IsoFromMillis(now)
	jobs := s.readJobs()
	cancelled := make([]AgentCronJob, 0)
	for i := range jobs {
		job := &jobs[i]
		if job.ActiveSessionID != activeSessionID || job.Source == nil || *job.Source != "rlm_heartbeat" || (job.Status != JobStatusActive && job.Status != JobStatusPaused) {
			continue
		}
		job.Status = JobStatusCancelled
		job.NextRunAt = nil
		job.UpdatedAt = nowISO
		cancelled = append(cancelled, *job)
	}
	if len(cancelled) > 0 {
		if err := s.writeJobs(jobs); err != nil {
			return nil, err
		}
	}
	return cancelled, nil
}
