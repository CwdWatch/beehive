package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

// SessionArtifactDir returns the durable scheduled-job partition for a session file.
// The partition is a sibling of the sessions directory, keyed by session ID.
func SessionArtifactDir(sessionFile, sessionID string) (string, bool) {
	parent := filepath.Dir(sessionFile)
	if parent == "." || parent == sessionFile {
		return "", false
	}
	root := filepath.Dir(parent)
	if root == "." || root == parent {
		return "", false
	}
	return filepath.Join(root, "session-artifacts", sessionID), true
}

// RegisterSessionJobArtifact connects a persisted session to its isolated job catalog.
// In-memory sessions have no session file and therefore no durable artifact partition.
func RegisterSessionJobArtifact(store *core.AgentCronJobStore, sessionFile, sessionID string) bool {
	if store == nil || sessionFile == "" || sessionID == "" {
		return false
	}
	dir, ok := SessionArtifactDir(sessionFile, sessionID)
	if !ok {
		return false
	}
	return store.RegisterSessionArtifact(sessionID, dir)
}

// SessionJobBinding records the live worker identity used when reattaching scheduled jobs.
type SessionJobBinding struct {
	ActiveSessionID string
	SessionID       string
	SessionFile     string
	Cwd             string
}

// BindSessionJobArtifact registers the artifact partition and returns the identity tuple used
// by the store's rebind operation. A false result means the session is not persisted.
func BindSessionJobArtifact(store *core.AgentCronJobStore, binding SessionJobBinding) (core.SessionBinding, bool) {
	if binding.SessionFile == "" || binding.SessionID == "" {
		return core.SessionBinding{}, false
	}
	RegisterSessionJobArtifact(store, binding.SessionFile, binding.SessionID)
	return core.SessionBinding{
		ActiveSessionID: binding.ActiveSessionID,
		SessionID:       binding.SessionID,
		SessionFile:     binding.SessionFile,
		Cwd:             binding.Cwd,
	}, true
}

// ScheduledJobOutcome is the scheduler's typed fire verdict. A skipped fire is
// deferred without changing the job's durable schedule; errors are returned to
// the hook's owner for logging/telemetry.
type ScheduledJobOutcome uint8

const (
	ScheduledJobRan ScheduledJobOutcome = iota
	ScheduledJobSkipped
)

// ScheduledJobHooks owns the session-specific routing and persistence details.
// RunScheduledJob must not return until the queued turn settles or the fire is
// durably admitted to an inbox. PersistedTargetGone prevents reviving closed sessions.
type ScheduledJobHooks interface {
	PersistedTargetGone(core.AgentCronJob) bool
	HeartbeatActivity() core.HeartbeatSessionActivity
	RunScheduledJob(context.Context, core.AgentCronJob) (ScheduledJobOutcome, error)
	SettleScheduledJob(core.AgentCronJob, ScheduledJobOutcome, error) error
}

const scheduledJobFireTimeout = 15 * time.Minute

// AgentCronScheduler scans the shared catalog and delegates due jobs to the
// session queue hooks. Wake re-arms the timer after mutations or new bindings.
type AgentCronScheduler struct {
	store   *core.AgentCronJobStore
	hooks   ScheduledJobHooks
	wakeCh  chan struct{}
	mu      sync.Mutex
	started bool
	cancel  context.CancelFunc
	fired   map[string]string
}

func NewAgentCronScheduler(store *core.AgentCronJobStore, hooks ScheduledJobHooks) *AgentCronScheduler {
	return &AgentCronScheduler{store: store, hooks: hooks, wakeCh: make(chan struct{}, 1), fired: make(map[string]string)}
}

func (s *AgentCronScheduler) Start(ctx context.Context) {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	s.cancel, s.started = cancel, true
	s.mu.Unlock()
	go s.loop(ctx)
	s.Wake()
}

func (s *AgentCronScheduler) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	s.cancel, s.started = nil, false
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *AgentCronScheduler) Wake() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

func (s *AgentCronScheduler) loop(ctx context.Context) {
	for {
		jobs, err := s.store.Due(core.NowMillis())
		if err == nil && len(jobs) != 0 {
			for _, job := range jobs {
				if err := ctx.Err(); err != nil {
					return
				}
				if job.NextRunAt != nil && s.fired[job.ID] == *job.NextRunAt {
					continue
				}
				if s.hooks.PersistedTargetGone(job) {
					_ = s.store.CancelJobsForSession(core.CancelJobsFilter{SessionFile: &job.SessionFile}, core.NowMillis())
					continue
				}
				if core.ShouldDeferHeartbeatCronJob(job, s.hooks.HeartbeatActivity()) {
					continue
				}
				fireCtx, cancel := context.WithTimeout(ctx, scheduledJobFireTimeout)
				outcome, fireErr := s.hooks.RunScheduledJob(fireCtx, job)
				timedOut := errors.Is(fireCtx.Err(), context.DeadlineExceeded)
				cancel()
				if timedOut {
					outcome = ScheduledJobSkipped
				}
				if settleErr := s.hooks.SettleScheduledJob(job, outcome, fireErr); settleErr != nil && job.NextRunAt != nil {
					s.fired[job.ID] = *job.NextRunAt
				}
			}
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return
		case <-s.wakeCh:
			if !timer.Stop() {
				<-timer.C
			}
		case <-timer.C:
		}
	}
}

// ScheduledJobs owns the artifact store and starts the shared scheduler when a
// persisted session binds. The callback receives real catalog jobs, never stubs.
type ScheduledJobs struct {
	Store     *core.AgentCronJobStore
	Scheduler *AgentCronScheduler
}

func NewScheduledJobs(hooks ScheduledJobHooks) *ScheduledJobs {
	store := core.NewSessionArtifactCronJobStore()
	return &ScheduledJobs{Store: store, Scheduler: NewAgentCronScheduler(store, hooks)}
}

func (s *ScheduledJobs) BindSession(ctx context.Context, binding SessionJobBinding) (bool, error) {
	if _, ok := BindSessionJobArtifact(s.Store, binding); !ok {
		return false, nil
	}
	s.Scheduler.Start(ctx)
	s.Scheduler.Wake()
	return true, nil
}

func (s *ScheduledJobs) Wake() { s.Scheduler.Wake() }

// ScheduledQueue is implemented by a live worker. It supplies the session-local
// pieces of the Rust QueueHooks without making the catalog depend on worker internals.
type ScheduledQueue interface {
	Activity() core.HeartbeatSessionActivity
	PersistedTargetGone(core.AgentCronJob) bool
	QueueScheduledFire(context.Context, core.AgentCronJob) (ScheduledJobOutcome, error)
	SettleScheduledJob(core.AgentCronJob, ScheduledJobOutcome, error) error
	RemoveQueuedHeartbeat(core.AgentCronJob)
}

// QueueHooks applies heartbeat admission rules and routes fires into one live session.
type QueueHooks struct{ Queue ScheduledQueue }

func (h QueueHooks) PersistedTargetGone(job core.AgentCronJob) bool {
	return h.Queue.PersistedTargetGone(job)
}
func (h QueueHooks) HeartbeatActivity() core.HeartbeatSessionActivity {
	return h.Queue.Activity()
}
func (h QueueHooks) RunScheduledJob(ctx context.Context, job core.AgentCronJob) (ScheduledJobOutcome, error) {
	return h.Queue.QueueScheduledFire(ctx, job)
}
func (h QueueHooks) SettleScheduledJob(job core.AgentCronJob, outcome ScheduledJobOutcome, fireErr error) error {
	return h.Queue.SettleScheduledJob(job, outcome, fireErr)
}
func (h QueueHooks) RemoveQueuedHeartbeat(job core.AgentCronJob) {
	if core.IsHeartbeatCronJob(job) {
		h.Queue.RemoveQueuedHeartbeat(job)
	}
}

// CancelSessionJobs durably cancels a session's jobs across its three identities.
func (s *ScheduledJobs) CancelSessionJobs(activeSessionID, sessionID, sessionFile string) error {
	return s.Store.CancelJobsForSession(core.CancelJobsFilter{
		ActiveSessionID: &activeSessionID,
		SessionID:       &sessionID,
		SessionFile:     &sessionFile,
	}, core.NowMillis())
}

// CancelSessionRlmHeartbeats removes only RLM-owned heartbeat jobs, preserving plain cron jobs.
func (s *ScheduledJobs) CancelSessionRlmHeartbeats(activeSessionID string) error {
	return s.Store.DeleteRlmHeartbeats(activeSessionID, core.NowMillis())
}

// CancelDeletedSessionJobs is best effort: deleting a saved session must not fail
// because its scheduled-job artifact is unreadable or cannot be updated.
func (s *ScheduledJobs) CancelDeletedSessionJobs(sessionFile string) {
	sessionID := filepath.Base(sessionFile)
	ext := filepath.Ext(sessionID)
	sessionID = sessionID[:len(sessionID)-len(ext)]
	if sessionID == "" {
		return
	}
	dir, ok := SessionArtifactDir(sessionFile, sessionID)
	if !ok {
		return
	}
	if _, err := os.Stat(filepath.Join(dir, core.SessionScheduledJobsFilename)); err != nil {
		return
	}
	s.Store.RegisterSessionArtifact(sessionID, dir)
	_ = s.Store.CancelJobsForSession(core.CancelJobsFilter{SessionFile: &sessionFile}, core.NowMillis())
}
