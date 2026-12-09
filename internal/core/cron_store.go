package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

const SessionScheduledJobsFilename = "scheduled-jobs.json"

type AgentCronDispatch struct {
	ID  string       `json:"id"`
	Job AgentCronJob `json:"job"`
}
type AgentCronDispatchRecord struct {
	ID           string `json:"id"`
	JobID        string `json:"jobId"`
	ClaimedAt    string `json:"claimedAt"`
	ScheduledFor string `json:"scheduledFor"`
}
type CronJobsState struct {
	Jobs       []AgentCronJob            `json:"jobs"`
	Dispatches []AgentCronDispatchRecord `json:"dispatches"`
}
type AgentCronJobStore struct {
	mu                       sync.Mutex
	heartbeatListenersMu     sync.RWMutex
	FilePath                 string
	sessionArtifactMode      bool
	artifactFiles            map[string]string
	jobs                     []AgentCronJob
	dispatches               []AgentCronDispatchRecord
	heartbeatChangeListeners []func()
}

func NewAgentCronJobStore(path string) *AgentCronJobStore {
	return &AgentCronJobStore{FilePath: path, artifactFiles: map[string]string{}}
}

func (s *AgentCronJobStore) OnHeartbeatChange(listener func()) {
	if listener == nil {
		return
	}
	s.heartbeatListenersMu.Lock()
	s.heartbeatChangeListeners = append(s.heartbeatChangeListeners, listener)
	s.heartbeatListenersMu.Unlock()
}

func (s *AgentCronJobStore) notifyHeartbeatChange() {
	s.heartbeatListenersMu.RLock()
	listeners := append([]func(){}, s.heartbeatChangeListeners...)
	s.heartbeatListenersMu.RUnlock()
	for _, listener := range listeners {
		listener()
	}
}

func heartbeatCatalogSignature(jobs []AgentCronJob) string {
	type entry struct {
		ID              string            `json:"id"`
		Status          JobStatus         `json:"status"`
		Source          *string           `json:"source"`
		RuntimeKind     *string           `json:"runtimeKind"`
		DeliveryMode    *DeliveryMode     `json:"deliveryMode"`
		ActiveSessionID string            `json:"activeSessionId"`
		SessionID       string            `json:"sessionId"`
		SessionFile     string            `json:"sessionFile"`
		Cwd             string            `json:"cwd"`
		Label           *string           `json:"label"`
		Prompt          string            `json:"prompt"`
		Schedule        AgentCronSchedule `json:"schedule"`
		CreatedAt       string            `json:"createdAt"`
		NextRunAt       *string           `json:"nextRunAt"`
		LastRunAt       *string           `json:"lastRunAt"`
		LastError       *string           `json:"lastError"`
		RunCount        uint64            `json:"runCount"`
	}
	entries := make([]entry, 0)
	for _, job := range jobs {
		if !IsHeartbeatCronJob(job) || (job.Status != JobStatusActive && job.Status != JobStatusPaused) {
			continue
		}
		entries = append(entries, entry{
			ID: job.ID, Status: job.Status, Source: job.Source, RuntimeKind: job.RuntimeKind,
			DeliveryMode: job.DeliveryMode, ActiveSessionID: job.ActiveSessionID,
			SessionID: job.SessionID, SessionFile: job.SessionFile, Cwd: job.Cwd,
			Label: job.Label, Prompt: job.Prompt, Schedule: job.Schedule, CreatedAt: job.CreatedAt,
			NextRunAt: job.NextRunAt, LastRunAt: job.LastRunAt, LastError: job.LastError, RunCount: job.RunCount,
		})
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	encoded, err := json.Marshal(entries)
	if err != nil {
		return ""
	}
	return string(encoded)
}
func (s *AgentCronJobStore) load() error {
	b, e := os.ReadFile(s.FilePath)
	if os.IsNotExist(e) {
		s.jobs = nil
		s.dispatches = nil
		return nil
	}
	if e != nil {
		return e
	}
	var st CronJobsState
	if e = json.Unmarshal(b, &st); e != nil {
		return e
	}
	s.jobs = st.Jobs
	s.dispatches = st.Dispatches
	return nil
}
func (s *AgentCronJobStore) save() error {
	if e := os.MkdirAll(filepath.Dir(s.FilePath), 0700); e != nil {
		return e
	}
	b, e := json.Marshal(CronJobsState{Jobs: s.jobs, Dispatches: s.dispatches})
	if e != nil {
		return e
	}
	tmp := s.FilePath + ".tmp"
	if e = os.WriteFile(tmp, b, 0600); e != nil {
		return e
	}
	return os.Rename(tmp, s.FilePath)
}
func (s *AgentCronJobStore) List() ([]AgentCronJob, error) {
	jobs, err := s.readJobsChecked()
	if err != nil {
		return nil, err
	}
	sort.SliceStable(jobs, func(i, j int) bool { return compareOptionalISO(jobs[i].NextRunAt, jobs[j].NextRunAt) < 0 })
	return jobs, nil
}

type CreateAgentCronJobInput struct {
	ActiveSessionID string
	SessionID       string
	SessionFile     string
	Cwd             string
	Label           *string
	Prompt          string
	ScheduleText    string
	Source          *string
	RuntimeKind     *string
	DeliveryMode    *DeliveryMode
	Now             *uint64
}
type SessionBinding struct{ ActiveSessionID, SessionID, SessionFile, Cwd string }
type CancelJobsFilter struct{ ActiveSessionID, SessionID, SessionFile *string }
type HeartbeatManagementAction string

const (
	HeartbeatManagementPause  HeartbeatManagementAction = "pause"
	HeartbeatManagementResume HeartbeatManagementAction = "resume"
	HeartbeatManagementStop   HeartbeatManagementAction = "stop"
)

type HeartbeatEdit struct {
	Prompt, ScheduleText string
	Label                *string
	DeliveryMode         DeliveryMode
}
type RlmHeartbeatStatusUpdate string

const (
	RlmHeartbeatPause  RlmHeartbeatStatusUpdate = "pause"
	RlmHeartbeatResume RlmHeartbeatStatusUpdate = "resume"
)

type RlmHeartbeatUpdate struct {
	Label, Prompt, ScheduleText *string
	Status                      *RlmHeartbeatStatusUpdate
	DeliveryMode                *DeliveryMode
	Now                         *uint64
}
type RecordRunOptions struct {
	Now   *uint64
	Error *string
}
type DispatchResultOptions struct {
	Now     *uint64
	Outcome string
	Error   *string
}

func NewSessionArtifactCronJobStore() *AgentCronJobStore {
	return &AgentCronJobStore{sessionArtifactMode: true, artifactFiles: map[string]string{}}
}
func (s *AgentCronJobStore) RegisterSessionArtifact(sessionID, dir string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.sessionArtifactMode {
		return false
	}
	p := filepath.Join(dir, SessionScheduledJobsFilename)
	if s.artifactFiles[sessionID] == p {
		return false
	}
	s.artifactFiles[sessionID] = p
	return true
}
func ReadScheduledJobsArtifact(path string) []AgentCronJob {
	return ReadJobsState(path).Jobs
}
func (s *AgentCronJobStore) SessionArtifacts() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]string{}
	for k, v := range s.artifactFiles {
		out[k] = v
	}
	return out
}
