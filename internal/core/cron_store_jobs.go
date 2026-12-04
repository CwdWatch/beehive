package core

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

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
		if s.sessionArtifactMode && filepath.Base(filepath.Dir(path)) != input.SessionID {
			return nil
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
func (s *AgentCronJobStore) List() ([]AgentCronJob, error) {
	jobs := s.readJobs()
	sort.SliceStable(jobs, func(i, j int) bool { return compareOptionalISO(jobs[i].NextRunAt, jobs[j].NextRunAt) < 0 })
	return jobs, nil
}
func (s *AgentCronJobStore) Due(now uint64) ([]AgentCronJob, error) {
	jobs := s.readJobs()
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
	_, err := s.mutateStates(func(state *CronJobsState) []AgentCronDispatch {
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
	})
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
func derefString(v *string) string {
	if v == nil {
		return ""
	}
	return *v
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
		scheduled := derefString(job.NextRunAt)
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
				if job.Schedule.Kind == ScheduleKindOnce {
					job.Status = JobStatusCompleted
				}
				next, e := NextRunAtForSchedule(job.Schedule, now)
				job.NextRunAt = nil
				if e == nil && next != nil {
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
func (s *AgentCronJobStore) recoverInterruptedDispatches(now uint64) ([]AgentCronJob, error) {
	recovered := make([]AgentCronJob, 0)
	_, err := s.mutateStates(func(state *CronJobsState) []AgentCronDispatch {
		if len(state.Dispatches) == 0 {
			return nil
		}
		interrupted := map[string]bool{}
		for _, d := range state.Dispatches {
			interrupted[d.JobID] = true
		}
		state.Dispatches = nil
		nowISO := IsoFromMillis(now)
		for i := range state.Jobs {
			job := &state.Jobs[i]
			if !interrupted[job.ID] || job.Status != JobStatusActive {
				continue
			}
			if job.Schedule.Kind == ScheduleKindOnce {
				job.Status = JobStatusCompleted
			}
			job.LastError = stringPtr("Interrupted before scheduled operation completion")
			job.UpdatedAt = nowISO
			recovered = append(recovered, *job)
		}
		return nil
	})
	return recovered, err
}
func (s *AgentCronJobStore) nextActiveRunAt() (*uint64, error) {
	var earliest *uint64
	for _, job := range s.readJobs() {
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

func (s *AgentCronJobStore) readJobs() []AgentCronJob {
	jobs := make([]AgentCronJob, 0)
	for _, state := range s.readStates() {
		jobs = append(jobs, state.Jobs...)
	}
	return jobs
}
func (s *AgentCronJobStore) readStates() []CronJobsState {
	s.mu.Lock()
	defer s.mu.Unlock()
	paths := s.statePathsLocked()
	states := make([]CronJobsState, 0, len(paths))
	err := s.withFileLocks(paths, func() error {
		for _, path := range paths {
			state, e := readCronState(path)
			if e != nil {
				return e
			}
			states = append(states, state)
		}
		return nil
	})
	if err != nil {
		return make([]CronJobsState, 0)
	}
	return states
}
func (s *AgentCronJobStore) writeJobs(jobs []AgentCronJob) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	paths := s.statePathsLocked()
	return s.withFileLocks(paths, func() error {
		for _, path := range paths {
			state, err := readCronState(path)
			if err != nil {
				return err
			}
			next := make([]AgentCronJob, 0)
			for _, job := range jobs {
				if !s.sessionArtifactMode || job.SessionID == filepath.Base(filepath.Dir(path)) {
					next = append(next, job)
				}
			}
			if !s.sessionArtifactMode {
				state.Jobs = mergeFreshCronJobs(state.Jobs, next)
			} else {
				state.Jobs = next
			}
			if err = WriteJobsState(path, state); err != nil {
				return err
			}
		}
		return nil
	})
}
func (s *AgentCronJobStore) mutateStates(mutator func(*CronJobsState) []AgentCronDispatch) ([]AgentCronDispatch, error) {
	return s.mutateStatesForPath(func(_ string, state *CronJobsState) []AgentCronDispatch { return mutator(state) })
}
func (s *AgentCronJobStore) mutateStatesForPath(mutator func(string, *CronJobsState) []AgentCronDispatch) ([]AgentCronDispatch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	paths := s.statePathsLocked()
	result := make([]AgentCronDispatch, 0)
	err := s.withFileLocks(paths, func() error {
		for _, path := range paths {
			state, e := readCronState(path)
			if e != nil {
				return e
			}
			before, _ := json.Marshal(state)
			result = append(result, mutator(path, &state)...)
			after, _ := json.Marshal(state)
			if string(before) != string(after) {
				if e = WriteJobsState(path, state); e != nil {
					return e
				}
			}
		}
		return nil
	})
	return result, err
}

func (s *AgentCronJobStore) withFileLocks(paths []string, fn func() error) error {
	paths = append([]string(nil), paths...)
	sort.Strings(paths)
	files := make([]*os.File, 0, len(paths))
	defer func() {
		for i := len(files) - 1; i >= 0; i-- {
			_ = syscall.Flock(int(files[i].Fd()), syscall.LOCK_UN)
			_ = files[i].Close()
		}
	}()
	for _, path := range paths {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		files = append(files, f)
		deadline := time.Now().Add(time.Second)
		for {
			err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
			if err == nil {
				break
			}
			if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
				return err
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("cron jobs state lock not acquired; skipped")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	return fn()
}
func readCronState(path string) (CronJobsState, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return CronJobsState{}, nil
	}
	if err != nil {
		return CronJobsState{}, err
	}
	var state CronJobsState
	if err = json.Unmarshal(raw, &state); err != nil {
		return CronJobsState{}, err
	}
	return state, nil
}
func (s *AgentCronJobStore) writeJobs(jobs []AgentCronJob) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	paths := s.statePathsLocked()
	for _, path := range paths {
		state, err := readCronState(path)
		if err != nil {
			return err
		}
		next := make([]AgentCronJob, 0)
		for _, job := range jobs {
			if !s.sessionArtifactMode || job.SessionID == filepath.Base(filepath.Dir(path)) {
				next = append(next, job)
			}
		}
		if !s.sessionArtifactMode {
			state.Jobs = mergeFreshCronJobs(state.Jobs, next)
		} else {
			state.Jobs = next
		}
		if err = WriteJobsState(path, state); err != nil {
			return err
		}
	}
	return nil
}
func mergeFreshCronJobs(current, next []AgentCronJob) []AgentCronJob {
	byID := make(map[string]AgentCronJob, len(current)+len(next))
	for _, job := range current {
		byID[job.ID] = job
	}
	for _, job := range next {
		if old, ok := byID[job.ID]; !ok || compareOptionalISO(&job.UpdatedAt, &old.UpdatedAt) >= 0 {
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
func resolveCronPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return filepath.Clean(abs)
}
func (s *AgentCronJobStore) mutateStates(mutator func(*CronJobsState) []AgentCronDispatch) ([]AgentCronDispatch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	paths := s.statePathsLocked()
	result := make([]AgentCronDispatch, 0)
	for _, path := range paths {
		state, err := readCronState(path)
		if err != nil {
			return nil, err
		}
		before, _ := json.Marshal(state)
		result = append(result, mutator(&state)...)
		after, _ := json.Marshal(state)
		if string(before) != string(after) {
			if err = WriteJobsState(path, state); err != nil {
				return nil, err
			}
		}
	}
	return result, nil
}

func (s *AgentCronJobStore) withFileLocks(paths []string, fn func() error) error {
	paths = append([]string(nil), paths...)
	sort.Strings(paths)
	files := make([]*os.File, 0, len(paths))
	defer func() {
		for i := len(files) - 1; i >= 0; i-- {
			_ = syscall.Flock(int(files[i].Fd()), syscall.LOCK_UN)
			_ = files[i].Close()
		}
	}()
	for _, path := range paths {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		files = append(files, f)
		if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
			return err
		}
	}
	return fn()
}
