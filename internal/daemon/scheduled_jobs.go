package daemon

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

// SessionArtifactDir returns the durable scheduled-job partition for a session file.
// The partition is a sibling of the sessions directory, keyed by session ID.
func SessionArtifactDir(sessionFile, sessionID string) (string, bool) {
	parent := filepath.Dir(sessionFile)
	if parent == sessionFile || parent == "." && filepath.Base(sessionFile) == sessionFile {
		return "", false
	}
	root := filepath.Dir(parent)
	if root == parent {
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
	if store == nil || binding.SessionFile == "" || binding.SessionID == "" {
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

// ScheduledJobHooks owns session-specific routing and persistence. RunScheduledJob must
// not return until the queued turn settles or the fire is durably admitted to an inbox.
// SettleScheduledJob persists run counts, retry/backoff, next-run state, and one-shot
// completion. PersistedTargetGone prevents reviving closed sessions.
type ScheduledJobHooks interface {
	PersistedTargetGone(core.AgentCronJob) bool
	RebindSessionJobs(core.SessionBinding) error
	HeartbeatActivity() core.HeartbeatSessionActivity
	RunScheduledJob(context.Context, core.AgentCronJob) (ScheduledJobOutcome, error)
	SettleScheduledJob(core.AgentCronJob, ScheduledJobOutcome, error) error
	CancelJobsForSession(core.CancelJobsFilter, uint64) ([]core.AgentCronJob, error)
	CancelSessionRlmHeartbeats(string, uint64) ([]core.AgentCronJob, error)
	RemoveQueuedHeartbeat(core.AgentCronJob)
	SetHeartbeatInboxRoute(HeartbeatInboxRoute)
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
		jobs := dueScheduledArtifactJobs(s.store, core.NowMillis())
		if len(jobs) != 0 {
			for _, job := range jobs {
				if err := ctx.Err(); err != nil {
					return
				}
				if job.NextRunAt != nil && s.fired[job.ID] == *job.NextRunAt {
					continue
				}
				if s.hooks.PersistedTargetGone(job) {
					cancelled, err := s.hooks.CancelJobsForSession(core.CancelJobsFilter{SessionFile: &job.SessionFile}, core.NowMillis())
					if err != nil {
						log.Printf("failed to cancel scheduled jobs for closed session: %v", err)
					} else {
						for _, cancelledJob := range cancelled {
							s.hooks.RemoveQueuedHeartbeat(cancelledJob)
						}
					}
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
					outcome, fireErr = ScheduledJobSkipped, nil
				}
				if settleErr := s.hooks.SettleScheduledJob(job, outcome, fireErr); settleErr != nil {
					log.Printf("failed to settle scheduled job %s: %v", job.ID, settleErr)
					if job.NextRunAt != nil {
						s.fired[job.ID] = *job.NextRunAt
					}
				}
			}
		}
		timer := time.NewTimer(nextScheduledWakeDelay(s.store, core.NowMillis(), s.fired))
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
	Store             *core.AgentCronJobStore
	Scheduler         *AgentCronScheduler
	eventsMu          sync.RWMutex
	onHeartbeatChange func()
}

func NewScheduledJobs(hooks ScheduledJobHooks) *ScheduledJobs {
	store := core.NewSessionArtifactCronJobStore()
	return &ScheduledJobs{Store: store, Scheduler: NewAgentCronScheduler(store, hooks)}
}

func (s *ScheduledJobs) BindSession(ctx context.Context, binding SessionJobBinding) (bool, error) {
	storeBinding, ok := BindSessionJobArtifact(s.Store, binding)
	if !ok {
		return false, nil
	}
	if err := s.Scheduler.hooks.RebindSessionJobs(storeBinding); err != nil {
		return false, err
	}
	s.Scheduler.Start(ctx)
	s.Scheduler.Wake()
	return true, nil
}

func (s *ScheduledJobs) Wake() { s.Scheduler.Wake() }

// SetHeartbeatChangeHandler installs the daemon-wide heartbeat catalog notification.
func (s *ScheduledJobs) SetHeartbeatChangeHandler(handler func()) {
	s.eventsMu.Lock()
	s.onHeartbeatChange = handler
	s.eventsMu.Unlock()
}

func (s *ScheduledJobs) notifyHeartbeatChange() {
	s.eventsMu.RLock()
	handler := s.onHeartbeatChange
	s.eventsMu.RUnlock()
	if handler != nil {
		handler()
	}
}

// ScheduledQueue supplies the session-local pieces of the Rust QueueHooks without
// making the catalog depend on worker internals. QueueScheduledFire must enqueue
// plain cron prompts on follow-up and heartbeat custom-message rows on the configured
// delivery lane, replacing older queued fires with the same heartbeat queue key. It
// must checkpoint admission, notify the worker, honor the provided fire deadline,
// and wait for the settle handshake. RemoveQueuedHeartbeat removes the key from both
// lanes and checkpoints the purge
// so recovery cannot replay a withdrawn heartbeat.
type ScheduledQueue interface {
	Activity() core.HeartbeatSessionActivity
	PersistedTargetGone(core.AgentCronJob) bool
	RebindSessionJobs(core.SessionBinding) error
	QueueScheduledFire(context.Context, core.AgentCronJob) (ScheduledJobOutcome, error)
	SettleScheduledJob(core.AgentCronJob, ScheduledJobOutcome, error) error
	CancelJobsForSession(core.CancelJobsFilter, uint64) ([]core.AgentCronJob, error)
	CancelSessionRlmHeartbeats(string, uint64) ([]core.AgentCronJob, error)
	RemoveQueuedHeartbeat(core.AgentCronJob)
}

// QueueHooks applies heartbeat admission rules and routes fires into one live session.
type QueueHooks struct {
	Queue   ScheduledQueue
	inboxMu sync.RWMutex
	inbox   HeartbeatInboxRoute
}

func NewQueueHooks(queue ScheduledQueue) *QueueHooks { return &QueueHooks{Queue: queue} }

func (h *QueueHooks) PersistedTargetGone(job core.AgentCronJob) bool {
	return h.Queue.PersistedTargetGone(job)
}
func (h *QueueHooks) RebindSessionJobs(binding core.SessionBinding) error {
	return h.Queue.RebindSessionJobs(binding)
}
func (h *QueueHooks) HeartbeatActivity() core.HeartbeatSessionActivity {
	return h.Queue.Activity()
}
func (h *QueueHooks) RunScheduledJob(ctx context.Context, job core.AgentCronJob) (ScheduledJobOutcome, error) {
	h.inboxMu.RLock()
	route := h.inbox
	h.inboxMu.RUnlock()
	if core.IsHeartbeatCronJob(job) && route != nil && route.RouteHeartbeatFire(job) {
		return ScheduledJobRan, nil
	}
	return h.Queue.QueueScheduledFire(ctx, job)
}
func (h *QueueHooks) SettleScheduledJob(job core.AgentCronJob, outcome ScheduledJobOutcome, fireErr error) error {
	return h.Queue.SettleScheduledJob(job, outcome, fireErr)
}
func (h *QueueHooks) CancelJobsForSession(filter core.CancelJobsFilter, now uint64) ([]core.AgentCronJob, error) {
	return h.Queue.CancelJobsForSession(filter, now)
}
func (h *QueueHooks) CancelSessionRlmHeartbeats(session string, now uint64) ([]core.AgentCronJob, error) {
	return h.Queue.CancelSessionRlmHeartbeats(session, now)
}
func (h *QueueHooks) RemoveQueuedHeartbeat(job core.AgentCronJob) {
	if !core.IsHeartbeatCronJob(job) {
		return
	}
	h.inboxMu.RLock()
	route := h.inbox
	h.inboxMu.RUnlock()
	if route != nil {
		route.WithdrawHeartbeat(job.ID)
	}
	h.Queue.RemoveQueuedHeartbeat(job)
}
func (h *QueueHooks) SetHeartbeatInboxRoute(route HeartbeatInboxRoute) {
	h.inboxMu.Lock()
	h.inbox = route
	h.inboxMu.Unlock()
}

// CancelSessionJobs durably cancels a session's jobs across its three identities.
func (s *ScheduledJobs) CancelSessionJobs(activeSessionID, sessionID, sessionFile string) error {
	cancelled, err := s.Scheduler.hooks.CancelJobsForSession(core.CancelJobsFilter{
		ActiveSessionID: &activeSessionID,
		SessionID:       &sessionID,
		SessionFile:     &sessionFile,
	}, core.NowMillis())
	if err != nil {
		return err
	}
	for _, job := range cancelled {
		s.Scheduler.hooks.RemoveQueuedHeartbeat(job)
	}
	if len(cancelled) != 0 {
		s.Wake()
	}
	return nil
}

// CancelSessionRlmHeartbeats removes only RLM-owned heartbeat jobs, preserving plain cron jobs.
func (s *ScheduledJobs) CancelSessionRlmHeartbeats(activeSessionID string, isSubagent bool) error {
	if !isSubagent {
		return nil
	}
	cancelled, err := s.Scheduler.hooks.CancelSessionRlmHeartbeats(activeSessionID, core.NowMillis())
	if err != nil {
		return err
	}
	for _, job := range cancelled {
		s.Scheduler.hooks.RemoveQueuedHeartbeat(job)
	}
	if len(cancelled) != 0 {
		s.Wake()
	}
	return nil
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
	info, err := os.Stat(filepath.Join(dir, core.SessionScheduledJobsFilename))
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	s.Store.RegisterSessionArtifact(sessionID, dir)
	cancelled, err := s.Scheduler.hooks.CancelJobsForSession(core.CancelJobsFilter{SessionFile: &sessionFile}, core.NowMillis())
	if err != nil {
		log.Printf("failed to cancel deleted session jobs: %v", err)
		return
	}
	for _, job := range cancelled {
		s.Scheduler.hooks.RemoveQueuedHeartbeat(job)
	}
	if len(cancelled) != 0 {
		s.Wake()
	}
}

// dueScheduledArtifactJobs reads every registered partition, not the legacy
// single-file catalog: each persisted session owns its own scheduled-jobs.json.
func dueScheduledArtifactJobs(store *core.AgentCronJobStore, now uint64) []core.AgentCronJob {
	artifacts := store.SessionArtifacts()
	jobs := make([]core.AgentCronJob, 0)
	for _, path := range artifacts {
		for _, job := range core.ReadScheduledJobsArtifact(path) {
			if core.IsDueJob(job, now) {
				jobs = append(jobs, job)
			}
		}
	}
	sort.SliceStable(jobs, func(i, j int) bool {
		if jobs[i].NextRunAt == nil {
			return false
		}
		if jobs[j].NextRunAt == nil {
			return true
		}
		return *jobs[i].NextRunAt < *jobs[j].NextRunAt
	})
	return jobs
}

// HeartbeatMutation is called after a create/update/delete. A mutation that
// withdraws the fire removes its queued turn before waking the scheduler.
func (s *ScheduledJobs) HeartbeatMutation(job core.AgentCronJob, dropQueued bool) {
	if dropQueued {
		s.Scheduler.hooks.RemoveQueuedHeartbeat(job)
	}
	s.notifyHeartbeatChange()
	s.Wake()
}

// HeartbeatInboxRoute is the worker's late-bound durable inbox seam. RouteHeartbeatFire
// returns true only when the heartbeat prompt is durably admitted and its coalesced wake
// row is queued; false leaves delivery to the direct worker lane. Implementations check
// inbox enablement, liveness and active job status before admission. WithdrawHeartbeat
// removes the matching durable entry and refreshes existing wake rows when needed.
type HeartbeatInboxRoute interface {
	RouteHeartbeatFire(core.AgentCronJob) bool
	WithdrawHeartbeat(string) bool
}

func (s *ScheduledJobs) SetHeartbeatInboxRoute(route HeartbeatInboxRoute) {
	s.Scheduler.hooks.SetHeartbeatInboxRoute(route)
}

func nextScheduledWakeDelay(store *core.AgentCronJobStore, now uint64, fired map[string]string) time.Duration {
	var nearest time.Duration
	for _, path := range store.SessionArtifacts() {
		for _, job := range core.ReadScheduledJobsArtifact(path) {
			if job.Status != core.JobStatusActive || job.NextRunAt == nil || fired[job.ID] == *job.NextRunAt {
				continue
			}
			next, err := time.Parse(time.RFC3339Nano, *job.NextRunAt)
			if err != nil {
				continue
			}
			nextMillis := next.UnixMilli()
			if nextMillis <= int64(now) {
				return time.Second
			}
			delay := time.Duration(nextMillis-int64(now)) * time.Millisecond
			if nearest == 0 || delay < nearest {
				nearest = delay
			}
		}
	}
	if nearest == 0 {
		return 24 * time.Hour
	}
	return nearest
}
