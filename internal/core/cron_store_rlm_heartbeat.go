package core

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

func (s *AgentCronJobStore) ListRlmHeartbeats(activeSessionID string, includeInactive bool) ([]AgentCronJob, error) {
	jobs, err := s.readJobsChecked()
	if err != nil {
		return nil, err
	}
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
	_, err := s.mutateStates(func(state *CronJobsState) []AgentCronDispatch {
		last := -1
		for i := range state.Jobs {
			job := state.Jobs[i]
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
			state.Jobs[i] = next
			last = i
			copy := next
			updated = &copy
		}
		if last >= 0 {
			// A legacy state can contain duplicate rows for the same heartbeat.
			for i := last - 1; i >= 0; i-- {
				job := state.Jobs[i]
				if job.ID == id && job.ActiveSessionID == activeSessionID && job.Source != nil && *job.Source == "rlm_heartbeat" {
					state.Jobs = slices.Delete(state.Jobs, i, i+1)
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if matched && updated == nil {
		return nil, fmt.Errorf("RLM heartbeat update rejected (empty instruction or non-recurring schedule)")
	}
	return updated, nil
}

func (s *AgentCronJobStore) DeleteRlmHeartbeat(activeSessionID, id string, now uint64) (*AgentCronJob, error) {
	nowISO := IsoFromMillis(now)
	var deleted *AgentCronJob
	_, err := s.mutateStates(func(state *CronJobsState) []AgentCronDispatch {
		for i := range state.Jobs {
			job := &state.Jobs[i]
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
		return nil
	})
	if err != nil {
		return nil, err
	}
	return deleted, nil
}
func (s *AgentCronJobStore) CancelRlmHeartbeatsForSession(activeSessionID string, now uint64) ([]AgentCronJob, error) {
	nowISO := IsoFromMillis(now)
	cancelled := make([]AgentCronJob, 0)
	_, err := s.mutateStates(func(state *CronJobsState) []AgentCronDispatch {
		for i := range state.Jobs {
			job := &state.Jobs[i]
			if job.ActiveSessionID != activeSessionID || job.Source == nil || *job.Source != "rlm_heartbeat" || (job.Status != JobStatusActive && job.Status != JobStatusPaused) {
				continue
			}
			job.Status = JobStatusCancelled
			job.NextRunAt = nil
			job.UpdatedAt = nowISO
			cancelled = append(cancelled, *job)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return cancelled, nil
}
