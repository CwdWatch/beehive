package daemon

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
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
func RegisterSessionJobArtifact(store ScheduledJobStore, sessionFile, sessionID, agentDir string) bool {
	if store == nil || sessionFile == "" || sessionID == "" {
		return false
	}
	dir, ok := SessionArtifactDir(sessionFile, sessionID)
	if !ok {
		artifact := core.SessionArtifactDirForHome(agentDir, sessionID)
		if artifact == nil {
			return false
		}
		dir = *artifact
	}
	return store.RegisterSessionArtifact(sessionID, dir)
}

// SessionJobBinding records the live worker identity used when reattaching scheduled jobs.
type SessionJobBinding struct {
	ActiveSessionID string
	AgentDir        string
	SessionID       string
	SessionFile     string
	Cwd             string
}

// BindSessionJobArtifact registers the artifact partition and returns the identity tuple used
// by the store's rebind operation. A false result means the session is not persisted.
func BindSessionJobArtifact(store ScheduledJobStore, binding SessionJobBinding) (core.SessionBinding, bool) {
	if store == nil || binding.SessionFile == "" || binding.SessionID == "" {
		return core.SessionBinding{}, false
	}
	RegisterSessionJobArtifact(store, binding.SessionFile, binding.SessionID, binding.AgentDir)
	if _, ok := store.SessionArtifacts()[binding.SessionID]; !ok {
		return core.SessionBinding{}, false
	}
	return core.SessionBinding{
		ActiveSessionID: binding.ActiveSessionID,
		SessionID:       binding.SessionID,
		SessionFile:     binding.SessionFile,
		Cwd:             binding.Cwd,
	}, true
}

// ScheduledJobOutcome is the worker's typed fire verdict. A skipped fire is not
// counted as a run unless the scheduler reports an error alongside the verdict.
type ScheduledJobOutcome uint8

const (
	ScheduledJobRan ScheduledJobOutcome = iota
	ScheduledJobSkipped
)

// ScheduledJobStore is the persistence boundary for the scheduler. Every method must
// operate on all registered artifact partitions, not a worker-local in-memory list.
// RebindSessionJobs updates jobs matching any old live/session/file identity. ClaimDue
// atomically advances due schedules and records dispatch rows. GetClaimedJob returns
// only active jobs with a live claim. RecordDispatchResult releases the claim, records
// run/skip metadata, and completes one-shots; RecoverInterruptedDispatches releases
// orphaned claims. DeferNextRun only moves active jobs later. CancelJobsForSession
// matches any supplied identity and returns the rows changed; CancelSessionRlmHeartbeats
// affects only RLM heartbeat source rows. NextActiveRunAt returns the minimum active run.
type ScheduledJobStore interface {
	RegisterSessionArtifact(sessionID, dir string) bool
	SessionArtifacts() map[string]string
	SetHeartbeatChangeHandler(func())
	List() ([]core.AgentCronJob, error)
	RebindSessionJobs(core.SessionBinding) ([]core.AgentCronJob, error)
	RecoverInterruptedDispatches(now uint64) ([]core.AgentCronJob, error)
	ClaimDue(dueAt, claimedAt uint64) ([]core.AgentCronDispatch, error)
	GetClaimedJob(id string) (core.AgentCronJob, bool)
	RecordDispatchResult(dispatchID string, result core.DispatchResultOptions) (*core.AgentCronJob, error)
	DeferNextRun(id string, until uint64) (*core.AgentCronJob, error)
	NextActiveRunAt() (*uint64, error)
	CancelJobsForSession(core.CancelJobsFilter, uint64) ([]core.AgentCronJob, error)
	CancelSessionRlmHeartbeats(activeSessionID string, now uint64) ([]core.AgentCronJob, error)
}

// ScheduledJobHooks owns the session-specific activity, validation, and queue route.
// QueueScheduledFire must settle a delivered turn before returning; errors represent
// failed turns, while ScheduledJobSkipped with nil error records an intentional skip.
type ScheduledJobHooks interface {
	PersistedTargetGone(core.AgentCronJob) bool
	HeartbeatActivity() core.HeartbeatSessionActivity
	QueueScheduledFire(context.Context, core.AgentCronJob, string) (ScheduledJobOutcome, error)
	BeginDispatch(core.AgentCronDispatch) func()
	RemoveQueuedHeartbeat(core.AgentCronJob) error
	OnScheduledJobError(core.AgentCronJob, error)
	NowMillis() uint64
	SetHeartbeatInboxRoute(HeartbeatInboxRoute)
}

const (
	scheduledJobFireTimeout        = 15 * time.Minute
	failureBackoffBaseMS    uint64 = 120_000
	failureBackoffCapMS     uint64 = 3_600_000
	maxScheduledTimeoutMS   uint64 = 2_147_483_647
)

// AgentCronScheduler recovers claims, atomically claims due jobs, and serializes
// dispatches per active session while allowing unrelated sessions to run in parallel.
type AgentCronScheduler struct {
	store      ScheduledJobStore
	hooks      ScheduledJobHooks
	wakeCh     chan struct{}
	mu         sync.Mutex
	started    bool
	hasStarted bool
	generation uint64
	cancel     context.CancelFunc
	passMu     sync.Mutex
	failuresMu sync.Mutex
	failures   map[string]uint32
}

func NewAgentCronScheduler(store ScheduledJobStore, hooks ScheduledJobHooks) *AgentCronScheduler {
	return &AgentCronScheduler{store: store, hooks: hooks, wakeCh: make(chan struct{}, 1), failures: make(map[string]uint32)}
}

func (s *AgentCronScheduler) Start(ctx context.Context) {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	s.cancel, s.started = cancel, true
	s.generation++
	generation := s.generation
	recoverClaims := !s.hasStarted
	s.hasStarted = true
	s.mu.Unlock()
	if recoverClaims {
		if _, err := s.store.RecoverInterruptedDispatches(s.hooks.NowMillis()); err != nil {
			log.Printf("scheduled job recovery failed at start: %v", err)
		}
	}
	go s.loop(ctx, generation)
	s.Wake()
}

func (s *AgentCronScheduler) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	s.generation++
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

func (s *AgentCronScheduler) loop(ctx context.Context, generation uint64) {
	defer func() {
		s.mu.Lock()
		if s.generation == generation {
			s.cancel, s.started = nil, false
		}
		s.mu.Unlock()
	}()
	for {
		next, err := s.store.NextActiveRunAt()
		if err != nil {
			log.Printf("failed to read next scheduled job time: %v", err)
			if !waitScheduledWake(ctx, s.wakeCh, time.Second) {
				return
			}
			continue
		}
		if next == nil {
			select {
			case <-ctx.Done():
				return
			case <-s.wakeCh:
				continue
			}
		}
		delay := scheduledDelay(*next, s.hooks.NowMillis())
		if !waitScheduledWake(ctx, s.wakeCh, delay) {
			return
		}
		if ctx.Err() != nil {
			return
		}
		if _, err := s.RunDue(ctx, s.hooks.NowMillis()); err != nil {
			log.Printf("scheduled job dispatch pass failed: %v", err)
		}
	}
}

func waitScheduledWake(ctx context.Context, wake <-chan struct{}, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-wake:
		return true
	case <-timer.C:
		return true
	}
}

func scheduledDelay(next, now uint64) time.Duration {
	if next <= now {
		return time.Millisecond
	}
	delta := next - now
	if delta > maxScheduledTimeoutMS {
		delta = maxScheduledTimeoutMS
	}
	return time.Duration(delta) * time.Millisecond
}

// RunDue recovers interrupted claims before atomically claiming this pass's due jobs.
func (s *AgentCronScheduler) RunDue(ctx context.Context, now uint64) (int, error) {
	s.mu.Lock()
	stopped := s.hasStarted && !s.started
	s.mu.Unlock()
	if stopped {
		return 0, nil
	}
	if !s.passMu.TryLock() {
		return 0, nil
	}
	defer s.passMu.Unlock()
	if _, err := s.store.RecoverInterruptedDispatches(now); err != nil {
		return 0, err
	}
	dispatches, err := s.store.ClaimDue(now, s.hooks.NowMillis())
	if err != nil {
		return 0, err
	}
	type claimedDispatch struct {
		dispatch core.AgentCronDispatch
		end      func()
	}
	lanes := make(map[string][]claimedDispatch)
	for _, dispatch := range dispatches {
		session := dispatch.Job.ActiveSessionID
		lanes[session] = append(lanes[session], claimedDispatch{dispatch, s.hooks.BeginDispatch(dispatch)})
	}
	var wg sync.WaitGroup
	var ran atomic.Int64
	for _, lane := range lanes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, claim := range lane {
				if s.runDispatch(ctx, claim.dispatch, claim.end) != ScheduledJobSkipped {
					ran.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	return int(ran.Load()), nil
}

func (s *AgentCronScheduler) runDispatch(ctx context.Context, dispatch core.AgentCronDispatch, end func()) ScheduledJobOutcome {
	if end != nil {
		defer end()
	}
	job, ok := s.store.GetClaimedJob(dispatch.Job.ID)
	if !ok {
		_ = s.recordDispatch(dispatch, ScheduledJobSkipped, nil)
		return ScheduledJobSkipped
	}
	if s.hooks.PersistedTargetGone(job) {
		cancelled, err := s.store.CancelJobsForSession(core.CancelJobsFilter{SessionFile: &job.SessionFile}, s.hooks.NowMillis())
		if err != nil {
			s.hooks.OnScheduledJobError(job, err)
			errorText := err.Error()
			_ = s.recordDispatch(dispatch, ScheduledJobRan, &errorText)
			streak := s.noteFailure(job.ID)
			if _, deferErr := s.store.DeferNextRun(job.ID, s.hooks.NowMillis()+failureBackoffMS(streak)); deferErr != nil {
				log.Printf("failed to persist scheduled job backoff: %v", deferErr)
			}
			return ScheduledJobRan
		}
		for _, cancelledJob := range cancelled {
			if err := s.hooks.RemoveQueuedHeartbeat(cancelledJob); err != nil {
				log.Printf("failed to withdraw cancelled heartbeat: %v", err)
			}
		}
		_ = s.recordDispatch(dispatch, ScheduledJobSkipped, nil)
		return ScheduledJobSkipped
	}
	if core.ShouldDeferHeartbeatCronJob(job, s.hooks.HeartbeatActivity()) {
		_ = s.recordDispatch(dispatch, ScheduledJobSkipped, nil)
		return ScheduledJobSkipped
	}
	fireCtx, cancel := context.WithTimeout(ctx, scheduledJobFireTimeout)
	outcome, runErr := s.hooks.QueueScheduledFire(fireCtx, job, dispatch.ID)
	cancel()
	if runErr != nil {
		s.hooks.OnScheduledJobError(job, runErr)
	}
	if outcome == ScheduledJobSkipped && runErr == nil {
		_ = s.recordDispatch(dispatch, ScheduledJobSkipped, nil)
		return ScheduledJobSkipped
	}
	var errorText *string
	if runErr != nil {
		text := runErr.Error()
		errorText = &text
	}
	_ = s.recordDispatch(dispatch, ScheduledJobRan, errorText)
	if runErr != nil {
		streak := s.noteFailure(job.ID)
		if _, err := s.store.DeferNextRun(job.ID, s.hooks.NowMillis()+failureBackoffMS(streak)); err != nil {
			log.Printf("failed to persist scheduled job backoff: %v", err)
		}
	} else if outcome == ScheduledJobRan {
		s.clearFailure(job.ID)
	}
	if runErr != nil {
		return ScheduledJobRan
	}
	return outcome
}

func (s *AgentCronScheduler) recordDispatch(dispatch core.AgentCronDispatch, outcome ScheduledJobOutcome, errorText *string) error {
	name := "ran"
	if outcome == ScheduledJobSkipped && errorText == nil {
		name = "skipped"
	}
	now := s.hooks.NowMillis()
	_, err := s.store.RecordDispatchResult(dispatch.ID, core.DispatchResultOptions{Now: &now, Outcome: name, Error: errorText})
	if err != nil {
		log.Printf("failed to record scheduled dispatch result: %v", err)
	}
	return err
}

func (s *AgentCronScheduler) noteFailure(id string) uint32 {
	s.failuresMu.Lock()
	defer s.failuresMu.Unlock()
	if s.failures[id] < ^uint32(0) {
		s.failures[id]++
	}
	return s.failures[id]
}
func (s *AgentCronScheduler) clearFailure(id string) {
	s.failuresMu.Lock()
	defer s.failuresMu.Unlock()
	delete(s.failures, id)
}
func failureBackoffMS(streak uint32) uint64 {
	delay := failureBackoffBaseMS
	for i := uint32(1); i < streak && delay < failureBackoffCapMS; i++ {
		if delay > failureBackoffCapMS/2 {
			return failureBackoffCapMS
		}
		delay *= 2
	}
	if delay > failureBackoffCapMS {
		return failureBackoffCapMS
	}
	return delay
}

// ScheduledJobs owns the artifact store and starts the shared scheduler when a
// persisted session binds. The callback receives real catalog jobs, never stubs.
type ScheduledJobs struct {
	Store             ScheduledJobStore
	Scheduler         *AgentCronScheduler
	eventsMu          sync.RWMutex
	onHeartbeatChange func()
}

func NewScheduledJobs(store ScheduledJobStore, hooks ScheduledJobHooks) *ScheduledJobs {
	scheduled := &ScheduledJobs{Store: store, Scheduler: NewAgentCronScheduler(store, hooks)}
	store.SetHeartbeatChangeHandler(scheduled.notifyHeartbeatChange)
	return scheduled
}

func (s *ScheduledJobs) BindSession(ctx context.Context, binding SessionJobBinding) (bool, error) {
	storeBinding, ok := BindSessionJobArtifact(s.Store, binding)
	if !ok {
		return false, nil
	}
	if _, err := s.Store.RebindSessionJobs(storeBinding); err != nil {
		return false, err
	}
	s.Scheduler.Start(ctx)
	s.Scheduler.Wake()
	return true, nil
}

func (s *ScheduledJobs) Wake() { s.Scheduler.Wake() }

func (s *ScheduledJobs) List() ([]core.AgentCronJob, error) { return s.Store.List() }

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

// ScheduledQueue supplies the live worker's session-local state and queue actions.
// QueueScheduledFire enqueues plain cron prompts on follow-up and heartbeat custom
// rows on the configured lane, replacing the queued heartbeat key, checkpointing
// admission, and waiting for its settle handshake. It honors the fire context.
// RemoveQueuedHeartbeat performs the lane purge and inbox withdrawal under the same
// queue lock, refreshes remaining wake rows, and checkpoints recovery afterward.
type ScheduledQueue interface {
	Activity() core.HeartbeatSessionActivity
	PersistedTargetGone(core.AgentCronJob) bool
	QueueScheduledFire(context.Context, core.AgentCronJob, string) (ScheduledJobOutcome, error)
	BeginDispatch(core.AgentCronDispatch) func()
	RemoveQueuedHeartbeat(core.AgentCronJob, HeartbeatInboxRoute) error
	OnScheduledJobError(core.AgentCronJob, error)
	NowMillis() uint64
}

// QueueHooks routes heartbeat fires through the durable inbox when available,
// then falls back to the direct worker queue for disabled/unavailable inboxes.
type QueueHooks struct {
	Queue   ScheduledQueue
	inboxMu sync.RWMutex
	inbox   HeartbeatInboxRoute
}

func NewQueueHooks(queue ScheduledQueue) *QueueHooks { return &QueueHooks{Queue: queue} }
func (h *QueueHooks) PersistedTargetGone(job core.AgentCronJob) bool {
	return h.Queue.PersistedTargetGone(job)
}
func (h *QueueHooks) HeartbeatActivity() core.HeartbeatSessionActivity {
	return h.Queue.Activity()
}
func (h *QueueHooks) QueueScheduledFire(ctx context.Context, job core.AgentCronJob, dispatchID string) (ScheduledJobOutcome, error) {
	h.inboxMu.RLock()
	route := h.inbox
	h.inboxMu.RUnlock()
	if core.IsHeartbeatCronJob(job) && route != nil {
		routed, err := route.RouteHeartbeatFire(job, dispatchID)
		if err != nil {
			return ScheduledJobSkipped, err
		}
		if routed {
			return ScheduledJobRan, nil
		}
	}
	return h.Queue.QueueScheduledFire(ctx, job, dispatchID)
}
func (h *QueueHooks) BeginDispatch(dispatch core.AgentCronDispatch) func() {
	return h.Queue.BeginDispatch(dispatch)
}
func (h *QueueHooks) OnScheduledJobError(job core.AgentCronJob, err error) {
	h.Queue.OnScheduledJobError(job, err)
}
func (h *QueueHooks) NowMillis() uint64 { return h.Queue.NowMillis() }
func (h *QueueHooks) RemoveQueuedHeartbeat(job core.AgentCronJob) error {
	if !core.IsHeartbeatCronJob(job) {
		return nil
	}
	h.inboxMu.RLock()
	route := h.inbox
	h.inboxMu.RUnlock()
	return h.Queue.RemoveQueuedHeartbeat(job, route)
}
func (h *QueueHooks) SetHeartbeatInboxRoute(route HeartbeatInboxRoute) {
	h.inboxMu.Lock()
	h.inbox = route
	h.inboxMu.Unlock()
}

// CancelSessionJobs durably cancels a session's jobs across its three identities.
func (s *ScheduledJobs) CancelSessionJobs(activeSessionID, sessionID, sessionFile string) error {
	cancelled, err := s.Store.CancelJobsForSession(core.CancelJobsFilter{
		ActiveSessionID: &activeSessionID,
		SessionID:       &sessionID,
		SessionFile:     &sessionFile,
	}, s.Scheduler.hooks.NowMillis())
	if err != nil {
		return err
	}
	for _, job := range cancelled {
		if err := s.Scheduler.hooks.RemoveQueuedHeartbeat(job); err != nil {
			return err
		}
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
	cancelled, err := s.Store.CancelSessionRlmHeartbeats(activeSessionID, s.Scheduler.hooks.NowMillis())
	if err != nil {
		return err
	}
	for _, job := range cancelled {
		if err := s.Scheduler.hooks.RemoveQueuedHeartbeat(job); err != nil {
			return err
		}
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
	cancelled, err := s.Store.CancelJobsForSession(core.CancelJobsFilter{SessionFile: &sessionFile}, s.Scheduler.hooks.NowMillis())
	if err != nil {
		log.Printf("failed to cancel deleted session jobs: %v", err)
		return
	}
	for _, job := range cancelled {
		if err := s.Scheduler.hooks.RemoveQueuedHeartbeat(job); err != nil {
			log.Printf("failed to withdraw deleted-session heartbeat: %v", err)
		}
	}
}

// HeartbeatMutation is called after a create/update/delete. A mutation that
// withdraws the fire removes its queued turn before waking the scheduler.
func (s *ScheduledJobs) HeartbeatMutation(job core.AgentCronJob, dropQueued bool) error {
	if dropQueued {
		return s.Scheduler.hooks.RemoveQueuedHeartbeat(job)
	}
	s.Wake()
	return nil
}

// HeartbeatInboxRoute is the worker's late-bound durable inbox seam. RouteHeartbeatFire
// returns true only when the heartbeat prompt is durably admitted and its coalesced wake
// row is queued; false leaves delivery to the direct worker lane. Implementations check
// inbox enablement, liveness and active job status before admission. WithdrawHeartbeat
// removes the matching durable entry and refreshes existing wake rows when needed.
type HeartbeatInboxRoute interface {
	RouteHeartbeatFire(core.AgentCronJob, string) (bool, error)
	WithdrawHeartbeat(string) (bool, error)
}

func (s *ScheduledJobs) SetHeartbeatInboxRoute(route HeartbeatInboxRoute) {
	s.Scheduler.hooks.SetHeartbeatInboxRoute(route)
}
