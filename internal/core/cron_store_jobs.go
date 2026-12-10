package core

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"unicode/utf8"
)

const failureBackoffBaseMs uint64 = 120_000

type newCronJob struct {
	Source            string
	DeliveryMode      *DeliveryMode
	EmptyPromptError  string
	NotRecurringError string
}

func (s *AgentCronJobStore) Create(input CreateAgentCronJobInput) (AgentCronJob, error) {
	source := "cron"
	if input.Source != nil {
		source = *input.Source
	}
	return s.insertJob(input, newCronJob{Source: source, EmptyPromptError: "Cron job prompt cannot be empty"})
}
func (s *AgentCronJobStore) insertJob(input CreateAgentCronJobInput, newJob newCronJob) (AgentCronJob, error) {
	prompt := strings.TrimSpace(input.Prompt)
	if prompt == "" {
		return AgentCronJob{}, fmt.Errorf("%s", newJob.EmptyPromptError)
	}
	now := NowMillis()
	if input.Now != nil {
		now = *input.Now
	}
	schedule, next, err := ParseAgentCronSchedule(input.ScheduleText, now)
	if err != nil {
		return AgentCronJob{}, err
	}
	if newJob.NotRecurringError != "" && schedule.Kind == ScheduleKindOnce {
		return AgentCronJob{}, fmt.Errorf("%s", newJob.NotRecurringError)
	}
	id, err := newCronJobUUID()
	if err != nil {
		return AgentCronJob{}, fmt.Errorf("create cron job id: %w", err)
	}
	created := IsoFromMillis(now)
	label := normalizeCronLabel(input.Label)
	job := AgentCronJob{ID: id, Status: JobStatusActive, Source: stringPtr(newJob.Source), RuntimeKind: input.RuntimeKind, DeliveryMode: newJob.DeliveryMode, ActiveSessionID: input.ActiveSessionID, SessionID: input.SessionID, SessionFile: input.SessionFile, Cwd: input.Cwd, Label: label, Prompt: prompt, Schedule: schedule, CreatedAt: created, UpdatedAt: created, NextRunAt: stringPtr(IsoFromMillis(next))}
	inserted := false
	_, err = s.mutateStatesForPath(func(path string, state *CronJobsState) []AgentCronDispatch {
		if s.sessionArtifactMode {
			sessionID, registered := s.sessionIDForArtifactPathLocked(path)
			if !registered || sessionID != input.SessionID {
				return nil
			}
		}
		state.Jobs = append(state.Jobs, job)
		inserted = true
		return nil
	})
	if err != nil {
		return AgentCronJob{}, err
	}
	if !inserted {
		return AgentCronJob{}, fmt.Errorf("cron session artifact not registered: %s", input.SessionID)
	}
	return job, nil
}
func newCronJobUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
func normalizeCronLabel(label *string) *string {
	if label == nil {
		return nil
	}
	v := strings.TrimSpace(*label)
	if v == "" {
		return nil
	}
	return &v
}
func (s *AgentCronJobStore) Due(now uint64) ([]AgentCronJob, error) {
	jobs, err := s.readJobsChecked()
	if err != nil {
		return nil, err
	}
	due := make([]AgentCronJob, 0)
	for _, job := range jobs {
		if IsDueJob(job, now) {
			due = append(due, job)
		}
	}
	return due, nil
}
func (s *AgentCronJobStore) RebindSessionJobs(input SessionBinding) ([]AgentCronJob, error) {
	target := resolveCronPath(input.SessionFile)
	rebound := make([]AgentCronJob, 0)
	rebind := func(state *CronJobsState) []AgentCronDispatch {
		for i := range state.Jobs {
			job := &state.Jobs[i]
			if job.ActiveSessionID != input.ActiveSessionID && job.SessionID != input.SessionID && resolveCronPath(job.SessionFile) != target {
				continue
			}
			if job.ActiveSessionID == input.ActiveSessionID && job.SessionID == input.SessionID && resolveCronPath(job.SessionFile) == target && job.Cwd == input.Cwd {
				continue
			}
			job.ActiveSessionID = input.ActiveSessionID
			job.SessionID = input.SessionID
			job.SessionFile = input.SessionFile
			job.Cwd = input.Cwd
			rebound = append(rebound, *job)
		}
		return nil
	}
	if s.sessionArtifactMode {
		s.mu.Lock()
		paths := s.statePathsLocked()
		if _, ok := s.artifactFiles[input.SessionID]; !ok {
			s.mu.Unlock()
			return nil, fmt.Errorf("cron job session artifact not registered: %s", input.SessionID)
		}
		d, err := s.databaseForPaths(paths)
		if err == nil && d != nil {
			err = d.Tx(context.Background(), func(tx *sql.Tx) error {
				states := make(map[string]CronJobsState, len(paths))
				for _, path := range paths {
					session := s.databaseSession(path)
					state, err := readCronDatabaseState(tx, session)
					if err != nil {
						return err
					}
					rebind(&state)
					states[session] = state
				}
				moved := make(map[string]bool, len(rebound))
				for _, job := range rebound {
					moved[job.ID] = true
				}
				if len(moved) == 0 {
					return nil
				}
				var jobs []AgentCronJob
				var dispatches []AgentCronDispatchRecord
				for session, state := range states {
					if session == input.SessionID {
						continue
					}
					keptJobs := state.Jobs[:0]
					for _, job := range state.Jobs {
						if moved[job.ID] {
							jobs = append(jobs, job)
						} else {
							keptJobs = append(keptJobs, job)
						}
					}
					keptDispatches := state.Dispatches[:0]
					for _, dispatch := range state.Dispatches {
						if moved[dispatch.JobID] {
							dispatches = append(dispatches, dispatch)
						} else {
							keptDispatches = append(keptDispatches, dispatch)
						}
					}
					state.Jobs, state.Dispatches = keptJobs, keptDispatches
					states[session] = state
				}
				target := states[input.SessionID]
				target.Jobs = mergeFreshCronJobs(target.Jobs, jobs)
				target.Dispatches = append(target.Dispatches, dispatches...)
				states[input.SessionID] = target
				for session, state := range states {
					if err := writeCronDatabaseState(tx, session, state); err != nil {
						return err
					}
				}
				return nil
			})
		}
		s.mu.Unlock()
		if err == nil && len(rebound) != 0 {
			s.notifyHeartbeatChange()
		}
		return rebound, err
	}
	_, err := s.mutateStates(rebind)
	return rebound, err
}
func (s *AgentCronJobStore) CancelJobsForSession(filter CancelJobsFilter, now uint64) ([]AgentCronJob, error) {
	nowISO := IsoFromMillis(now)
	targetFile := ""
	if filter.SessionFile != nil {
		targetFile = resolveCronPath(*filter.SessionFile)
	}
	cancelled := make([]AgentCronJob, 0)
	_, err := s.mutateStates(func(state *CronJobsState) []AgentCronDispatch {
		for i := range state.Jobs {
			job := &state.Jobs[i]
			matches := filter.ActiveSessionID != nil && *filter.ActiveSessionID == job.ActiveSessionID || filter.SessionID != nil && *filter.SessionID == job.SessionID || filter.SessionFile != nil && resolveCronPath(job.SessionFile) == targetFile
			if !matches || (job.Status != JobStatusActive && job.Status != JobStatusPaused) {
				continue
			}
			job.Status = JobStatusCancelled
			job.NextRunAt = nil
			job.UpdatedAt = nowISO
			cancelled = append(cancelled, *job)
		}
		return nil
	})
	return cancelled, err
}
func (s *AgentCronJobStore) Cancel(id string, now uint64) (*AgentCronJob, error) {
	nowISO := IsoFromMillis(now)
	var cancelled *AgentCronJob
	_, err := s.mutateStates(func(state *CronJobsState) []AgentCronDispatch {
		for i := range state.Jobs {
			job := &state.Jobs[i]
			if job.ID != id || job.Status == JobStatusCancelled {
				continue
			}
			job.Status = JobStatusCancelled
			job.NextRunAt = nil
			job.UpdatedAt = nowISO
			copy := *job
			cancelled = &copy
			break
		}
		return nil
	})
	return cancelled, err
}
func (s *AgentCronJobStore) RecordRunResult(id string, result RecordRunOptions) (*AgentCronJob, error) {
	now := NowMillis()
	if result.Now != nil {
		now = *result.Now
	}
	nowISO := IsoFromMillis(now)
	var updated *AgentCronJob
	_, err := s.mutateStates(func(state *CronJobsState) []AgentCronDispatch {
		for i := range state.Jobs {
			job := &state.Jobs[i]
			if job.ID != id {
				continue
			}
			if job.Status != JobStatusActive {
				copy := *job
				updated = &copy
				return nil
			}
			var next *string
			switch job.Schedule.Kind {
			case ScheduleKindCron:
				v, e := NextRunAtForSchedule(job.Schedule, saturatingAdd(now, 1))
				if e == nil && v != nil {
					next = stringPtr(IsoFromMillis(*v))
				}
			case ScheduleKindInterval:
				v, e := NextRunAtForSchedule(job.Schedule, now)
				if e == nil && v != nil {
					next = stringPtr(IsoFromMillis(*v))
				}
			}
			if job.Schedule.Kind == ScheduleKindOnce {
				job.Status = JobStatusCompleted
			}
			job.NextRunAt = next
			job.LastRunAt = stringPtr(nowISO)
			job.LastError = result.Error
			job.RunCount++
			job.UpdatedAt = nowISO
			copy := *job
			updated = &copy
			break
		}
		return nil
	})
	return updated, err
}
func (s *AgentCronJobStore) DeferNextRun(id string, until uint64) (*AgentCronJob, error) {
	untilISO := IsoFromMillis(until)
	var updated *AgentCronJob
	_, err := s.mutateStates(func(state *CronJobsState) []AgentCronDispatch {
		for i := range state.Jobs {
			job := &state.Jobs[i]
			if job.ID != id || job.Status != JobStatusActive {
				continue
			}
			if job.NextRunAt != nil {
				if current, ok := parseISOMillis(*job.NextRunAt); ok && current >= until {
					break
				}
			}
			job.NextRunAt = &untilISO
			job.UpdatedAt = IsoFromMillis(NowMillis())
			copy := *job
			updated = &copy
			break
		}
		return nil
	})
	return updated, err
}
func (s *AgentCronJobStore) claimDue(dueAt, claimedAt uint64) ([]AgentCronDispatch, error) {
	return s.mutateStates(func(state *CronJobsState) []AgentCronDispatch { return claimDueInState(state, dueAt, claimedAt) })
}
func claimDueInState(state *CronJobsState, dueAt, claimedAt uint64) []AgentCronDispatch {
	claimedISO := IsoFromMillis(claimedAt)
	claimed := map[string]bool{}
	for _, dispatch := range state.Dispatches {
		claimed[dispatch.JobID] = true
	}
	result := make([]AgentCronDispatch, 0)
	for i := range state.Jobs {
		job := &state.Jobs[i]
		if !IsDueJob(*job, dueAt) {
			continue
		}
		scheduled := valueOrEmpty(job.NextRunAt)
		next, _ := NextRunAtForSchedule(job.Schedule, claimedAt)
		job.NextRunAt = nil
		if next != nil {
			job.NextRunAt = stringPtr(IsoFromMillis(*next))
		}
		job.UpdatedAt = claimedISO
		if claimed[job.ID] {
			job.LastSkippedAt = stringPtr(claimedISO)
			continue
		}
		id, err := newCronJobUUID()
		if err != nil {
			job.LastError = stringPtr(err.Error())
			continue
		}
		record := AgentCronDispatchRecord{ID: id, JobID: job.ID, ClaimedAt: claimedISO, ScheduledFor: scheduled}
		state.Dispatches = append(state.Dispatches, record)
		result = append(result, AgentCronDispatch{ID: id, Job: *job})
	}
	return result
}
func (s *AgentCronJobStore) getClaimedJob(id string) *AgentCronJob {
	for _, state := range s.readStates() {
		for _, d := range state.Dispatches {
			if d.JobID == id {
				for i := range state.Jobs {
					job := state.Jobs[i]
					if job.ID == id && job.Status == JobStatusActive {
						return &job
					}
				}
			}
		}
	}
	return nil
}
func (s *AgentCronJobStore) recordDispatchResult(dispatchID string, result DispatchResultOptions) (*AgentCronJob, error) {
	now := NowMillis()
	if result.Now != nil {
		now = *result.Now
	}
	nowISO := IsoFromMillis(now)
	var updated *AgentCronJob
	_, err := s.mutateStates(func(state *CronJobsState) []AgentCronDispatch {
		var dispatch *AgentCronDispatchRecord
		for i := range state.Dispatches {
			if state.Dispatches[i].ID == dispatchID {
				d := state.Dispatches[i]
				dispatch = &d
				break
			}
		}
		if dispatch == nil {
			return nil
		}
		kept := state.Dispatches[:0]
		for _, d := range state.Dispatches {
			if d.ID != dispatchID {
				kept = append(kept, d)
			}
		}
		state.Dispatches = kept
		for i := range state.Jobs {
			job := &state.Jobs[i]
			if job.ID != dispatch.JobID || job.Status != JobStatusActive {
				continue
			}
			if result.Outcome == "skipped" && result.Error == nil {
				job.NextRunAt = nil
				if job.Schedule.Kind == ScheduleKindOnce {
					job.NextRunAt = stringPtr(IsoFromMillis(saturatingAdd(now, failureBackoffBaseMs)))
				} else if next, e := NextRunAtForSchedule(job.Schedule, now); e == nil && next != nil {
					job.NextRunAt = stringPtr(IsoFromMillis(*next))
				}
				job.LastSkippedAt = stringPtr(nowISO)
				job.UpdatedAt = nowISO
			} else {
				if job.Schedule.Kind == ScheduleKindOnce {
					job.Status = JobStatusCompleted
				}
				job.LastRunAt = stringPtr(nowISO)
				job.LastError = result.Error
				job.RunCount++
				job.UpdatedAt = nowISO
			}
			copy := *job
			updated = &copy
		}
		return nil
	})
	return updated, err
}
func recoverInterruptedInState(state *CronJobsState, now uint64, recovered *[]AgentCronJob, dispatchIDs map[string]struct{}) {
	interrupted := make([]AgentCronDispatchRecord, 0, len(state.Dispatches))
	for _, dispatch := range state.Dispatches {
		if dispatchIDs == nil {
			interrupted = append(interrupted, dispatch)
		} else if _, ok := dispatchIDs[dispatch.ID]; ok {
			interrupted = append(interrupted, dispatch)
		}
	}
	if len(interrupted) == 0 {
		return
	}
	interruptedJobIDs := make(map[string]struct{}, len(interrupted))
	for _, dispatch := range interrupted {
		interruptedJobIDs[dispatch.JobID] = struct{}{}
	}
	if dispatchIDs == nil {
		state.Dispatches = nil
	} else {
		remaining := state.Dispatches[:0]
		for _, dispatch := range state.Dispatches {
			if _, remove := dispatchIDs[dispatch.ID]; !remove {
				remaining = append(remaining, dispatch)
			}
		}
		state.Dispatches = remaining
	}
	nowISO := IsoFromMillis(now)
	for i := range state.Jobs {
		job := &state.Jobs[i]
		if _, ok := interruptedJobIDs[job.ID]; !ok || job.Status != JobStatusActive {
			continue
		}
		if job.Schedule.Kind == ScheduleKindOnce {
			job.Status = JobStatusCompleted
		}
		job.LastError = stringPtr("Interrupted before scheduled operation completion")
		job.UpdatedAt = nowISO
		*recovered = append(*recovered, *job)
	}
}

func (s *AgentCronJobStore) recoverInterruptedDispatches(now uint64) ([]AgentCronJob, error) {
	recovered := make([]AgentCronJob, 0)
	_, err := s.mutateStates(func(state *CronJobsState) []AgentCronDispatch {
		recoverInterruptedInState(state, now, &recovered, nil)
		return nil
	})
	return recovered, err
}
func (s *AgentCronJobStore) nextActiveRunAt() (*uint64, error) {
	var earliest *uint64
	jobs, err := s.readJobsChecked()
	if err != nil {
		return nil, err
	}
	for _, job := range jobs {
		if job.Status != JobStatusActive || job.NextRunAt == nil {
			continue
		}
		when, ok := parseISOMillis(*job.NextRunAt)
		if ok && (earliest == nil || when < *earliest) {
			v := when
			earliest = &v
		}
	}
	return earliest, nil
}

func (s *AgentCronJobStore) readJobsChecked() ([]AgentCronJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	states, err := s.databaseStates(s.statePathsLocked())
	if err != nil {
		return nil, err
	}
	jobs := make([]AgentCronJob, 0)
	for _, state := range states {
		jobs = append(jobs, state.Jobs...)
	}
	return jobs, nil
}

func (s *AgentCronJobStore) readJobs() []AgentCronJob {
	jobs, _ := s.readJobsChecked()
	return jobs
}

func (s *AgentCronJobStore) readStates() []CronJobsState {
	s.mu.Lock()
	defer s.mu.Unlock()
	states, _ := s.databaseStates(s.statePathsLocked())
	return states
}

func (s *AgentCronJobStore) writeJobs(jobs []AgentCronJob) error {
	if s.sessionArtifactMode {
		return s.WriteJobsSessionArtifacts(jobs)
	}
	_, err := s.mutateStates(func(state *CronJobsState) []AgentCronDispatch {
		state.Jobs = mergeFreshCronJobs(state.Jobs, jobs)
		return nil
	})
	return err
}

func (s *AgentCronJobStore) mutateStates(mutator func(*CronJobsState) []AgentCronDispatch) ([]AgentCronDispatch, error) {
	return s.mutateStatesForPath(func(_ string, state *CronJobsState) []AgentCronDispatch { return mutator(state) })
}

func (s *AgentCronJobStore) mutateStatesForPath(mutator func(string, *CronJobsState) []AgentCronDispatch) ([]AgentCronDispatch, error) {
	previous := heartbeatCatalogSignature(s.readJobs())
	result := make([]AgentCronDispatch, 0)
	s.mu.Lock()
	paths := s.statePathsLocked()
	d, err := s.databaseForPaths(paths)
	if err == nil && d != nil {
		err = d.Tx(context.Background(), func(tx *sql.Tx) error {
			for _, path := range paths {
				session := s.databaseSession(path)
				state, err := readCronDatabaseState(tx, session)
				if err != nil {
					return err
				}
				before, err := json.Marshal(state)
				if err != nil {
					return err
				}
				result = append(result, mutator(path, &state)...)
				after, err := json.Marshal(state)
				if err != nil {
					return err
				}
				if string(before) != string(after) {
					if err := writeCronDatabaseState(tx, session, state); err != nil {
						return err
					}
				}
			}
			return nil
		})
	}
	s.mu.Unlock()
	if err == nil && heartbeatCatalogSignature(s.readJobs()) != previous {
		s.notifyHeartbeatChange()
	}
	return result, err
}

func readCronState(path string) (CronJobsState, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return CronJobsState{Jobs: []AgentCronJob{}, Dispatches: []AgentCronDispatchRecord{}}, nil
	}
	if err != nil {
		return CronJobsState{}, fmt.Errorf("read scheduled jobs %s: %w", path, err)
	}
	var fields map[string]json.RawMessage
	if !utf8.Valid(raw) || json.Unmarshal(raw, &fields) != nil || fields == nil {
		return CronJobsState{}, fmt.Errorf("invalid scheduled jobs JSON in %s", path)
	}
	var jobs, dispatches []json.RawMessage
	if string(fields["jobs"]) == "null" || json.Unmarshal(fields["jobs"], &jobs) != nil {
		return CronJobsState{}, fmt.Errorf("invalid scheduled jobs schema in %s", path)
	}
	if rawDispatches, ok := fields["dispatches"]; ok && (string(rawDispatches) == "null" || json.Unmarshal(rawDispatches, &dispatches) != nil) {
		return CronJobsState{}, fmt.Errorf("invalid scheduled jobs schema in %s", path)
	}
	state := decodeJobsState(raw)
	if len(state.Jobs) != len(jobs) || len(state.Dispatches) != len(dispatches) {
		return CronJobsState{}, fmt.Errorf("invalid scheduled jobs row in %s", path)
	}
	return state, nil
}
func mergeFreshCronJobs(current, next []AgentCronJob) []AgentCronJob {
	byID := make(map[string]AgentCronJob, len(current)+len(next))
	for _, job := range current {
		byID[job.ID] = job
	}
	for _, job := range next {
		if old, ok := byID[job.ID]; !ok || isAtLeastAsFresh(job, old) {
			byID[job.ID] = job
		}
	}
	result := make([]AgentCronJob, 0, len(byID))
	for _, job := range byID {
		result = append(result, job)
	}
	sort.SliceStable(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}
func compareOptionalISO(left, right *string) int {
	if left == nil && right == nil {
		return 0
	}
	if left == nil {
		return 1
	}
	if right == nil {
		return -1
	}
	l, _ := parseISOMillis(*left)
	r, _ := parseISOMillis(*right)
	if l < r {
		return -1
	}
	if l > r {
		return 1
	}
	return 0
}
