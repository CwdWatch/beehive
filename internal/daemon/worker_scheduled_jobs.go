package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/google/uuid"
)

type workerCronJobStore struct {
	*core.AgentCronJobStore
	changeMu sync.RWMutex
	onChange func()
}

func (s *workerCronJobStore) SetHeartbeatChangeHandler(handler func()) {
	s.changeMu.Lock()
	s.onChange = handler
	s.changeMu.Unlock()
}

func (s *workerCronJobStore) notifyChanged() {
	s.changeMu.RLock()
	handler := s.onChange
	s.changeMu.RUnlock()
	if handler != nil {
		handler()
	}
}

func (s *workerCronJobStore) Create(input core.CreateAgentCronJobInput) (core.AgentCronJob, error) {
	job, err := s.AgentCronJobStore.Create(input)
	if err == nil {
		s.notifyChanged()
	}
	return job, err
}

func (s *workerCronJobStore) Cancel(id string, now uint64) (*core.AgentCronJob, error) {
	job, err := s.AgentCronJobStore.Cancel(id, now)
	if err == nil && job != nil {
		s.notifyChanged()
	}
	return job, err
}

func (s *workerCronJobStore) EditHeartbeat(activeSessionID, id string, edit core.HeartbeatEdit, now uint64) (*core.AgentCronJob, error) {
	job, err := s.AgentCronJobStore.EditHeartbeat(activeSessionID, id, edit, now)
	if err == nil && job != nil {
		s.notifyChanged()
	}
	return job, err
}

func (s *workerCronJobStore) ManageHeartbeat(activeSessionID, id string, action core.HeartbeatManagementAction, now uint64) (*core.AgentCronJob, error) {
	job, err := s.AgentCronJobStore.ManageHeartbeat(activeSessionID, id, action, now)
	if err == nil && job != nil {
		s.notifyChanged()
	}
	return job, err
}

func (s *workerCronJobStore) RebindSessionJobs(binding core.SessionBinding) ([]core.AgentCronJob, error) {
	jobs, err := s.AgentCronJobStore.RebindSessionJobs(binding)
	if err == nil && len(jobs) != 0 {
		s.notifyChanged()
	}
	return jobs, err
}

func (s *workerCronJobStore) RecoverInterruptedDispatches(now uint64) ([]core.AgentCronJob, error) {
	jobs, err := s.AgentCronJobStore.RecoverInterruptedDispatches(now)
	if err == nil && len(jobs) != 0 {
		s.notifyChanged()
	}
	return jobs, err
}

func (s *workerCronJobStore) ClaimDue(dueAt, claimedAt uint64) ([]core.AgentCronDispatch, error) {
	dispatches, err := s.AgentCronJobStore.ClaimDue(dueAt, claimedAt)
	if err == nil && len(dispatches) != 0 {
		s.notifyChanged()
	}
	return dispatches, err
}

func (s *workerCronJobStore) RecordDispatchResult(dispatchID string, result core.DispatchResultOptions) (*core.AgentCronJob, error) {
	job, err := s.AgentCronJobStore.RecordDispatchResult(dispatchID, result)
	if err == nil && job != nil {
		s.notifyChanged()
	}
	return job, err
}

func (s *workerCronJobStore) DeferNextRun(id string, until uint64) (*core.AgentCronJob, error) {
	job, err := s.AgentCronJobStore.DeferNextRun(id, until)
	if err == nil && job != nil {
		s.notifyChanged()
	}
	return job, err
}

func (s *workerCronJobStore) CancelJobsForSession(filter core.CancelJobsFilter, now uint64) ([]core.AgentCronJob, error) {
	jobs, err := s.AgentCronJobStore.CancelJobsForSession(filter, now)
	if err == nil && len(jobs) != 0 {
		s.notifyChanged()
	}
	return jobs, err
}

func (s *workerCronJobStore) CancelSessionRlmHeartbeats(activeSessionID string, now uint64) ([]core.AgentCronJob, error) {
	jobs, err := s.AgentCronJobStore.CancelSessionRlmHeartbeats(activeSessionID, now)
	if err == nil && len(jobs) != 0 {
		s.notifyChanged()
	}
	return jobs, err
}

type workerScheduledJobs struct {
	jobs  *ScheduledJobs
	store *workerCronJobStore
	hooks *QueueHooks
}

func (s *workerScheduledJobs) Store() *workerCronJobStore { return s.store }
func (s *workerScheduledJobs) Wake()                      { s.jobs.Wake() }
func (s *workerScheduledJobs) RemoveQueuedHeartbeatFollowUp(job core.AgentCronJob) {
	s.hooks.RemoveQueuedHeartbeat(job)
}

func (w *Worker) sessionJobBinding() SessionJobBinding {
	w.Mu.Lock()
	defer w.Mu.Unlock()
	if w.Core == nil {
		return SessionJobBinding{}
	}
	return sessionJobBindingFromCore(w.Core)
}

func sessionJobBindingFromCore(session *SessionCore) SessionJobBinding {
	binding := SessionJobBinding{ActiveSessionID: session.ActiveSessionID, Cwd: session.CWD}
	if session.Store != nil {
		binding.SessionID = session.Store.Header.ID
		binding.SessionFile = session.Store.Path
	}
	return binding
}

func (w *Worker) bindCurrentStoreArtifact() bool {
	return w.bindStoreArtifact(*w.sessionSnapshot())
}

func (w *Worker) bindStoreArtifact(session SessionCore) bool {
	if w.scheduled == nil || session.Store == nil {
		return false
	}
	return RegisterSessionJobArtifact(w.scheduled.Store(), session.Store.Path, session.Store.Header.ID)
}

func (w *Worker) sessionSnapshot() *SessionCore {
	w.Mu.Lock()
	defer w.Mu.Unlock()
	if w.Core == nil {
		return &SessionCore{}
	}
	return &SessionCore{ActiveSessionID: w.Core.ActiveSessionID, Store: w.Core.Store, CWD: w.Core.CWD, RuntimeKind: w.Core.RuntimeKind}
}

func (w *Worker) runtimeKind() string {
	w.Mu.Lock()
	defer w.Mu.Unlock()
	if w.Core == nil {
		return ""
	}
	return w.Core.RuntimeKind
}

func (w *Worker) Activity() core.HeartbeatSessionActivity {
	w.Mu.Lock()
	defer w.Mu.Unlock()
	if w.Core == nil {
		return core.HeartbeatSessionActivity{}
	}
	coreState := w.Core
	return core.HeartbeatSessionActivity{
		IsStreaming:           coreState.Busy,
		IsCompacting:          coreState.Compacting,
		IsRetrying:            coreState.RetryAbortRequested,
		IsBashRunning:         w.userBash != nil && w.userBash.IsRunning(),
		HasPendingSessionWork: len(coreState.PendingNextTurn) != 0,
		UnfinishedActionCount: len(coreState.Steering) + len(coreState.FollowUp),
	}
}

func (w *Worker) PersistedTargetGone(job core.AgentCronJob) bool {
	binding := w.sessionJobBinding()
	if binding.SessionID == "" || binding.SessionFile == "" ||
		job.SessionID != binding.SessionID || !SameSessionFile(job.SessionFile, binding.SessionFile) {
		return true
	}
	info, ok := ReadSessionInfo(job.SessionFile)
	return !ok || info.ID != job.SessionID || info.State == nil || *info.State != "active"
}

func (w *Worker) QueueScheduledFire(ctx context.Context, job core.AgentCronJob) (ScheduledJobOutcome, error) {
	if w.PersistedTargetGone(job) {
		return ScheduledJobSkipped, nil
	}
	message := job.Prompt
	var customMessage json.RawMessage
	var preview, queueKey *string
	lane := LaneFollowUp
	jobID := job.ID
	admissionID := "scheduled:" + uuid.NewString()
	if core.IsHeartbeatCronJob(job) {
		row := core.CreateHeartbeatPromptMessage(job, core.NowMillis())
		custom, err := json.Marshal(row)
		if err != nil {
			return ScheduledJobSkipped, fmt.Errorf("encode heartbeat prompt: %w", err)
		}
		message = row.Content.Text
		label := core.HEARTBEAT_PROMPT_PREVIEW_LABEL + ": " + message
		preview = &label
		key := "heartbeat:" + jobID
		queueKey = &key
		customMessage = custom
		if job.DeliveryMode == nil || *job.DeliveryMode != core.DeliveryModeFollowUp {
			lane = LaneSteering
		}
	}
	item := QueuedItem{
		Message:       message,
		Preview:       preview,
		Priority:      PriorityBackground,
		CustomMessage: customMessage,
		QueueKey:      queueKey,
		AdmissionID:   &admissionID,
		QueueVisible:  true,
		Policy:        TurnInjected,
		Done:          make(chan TurnSettle, 1),
	}
	w.Mu.Lock()
	if !w.Core.Created || w.Core.ShutdownRequested || job.Status != core.JobStatusActive {
		w.Mu.Unlock()
		return ScheduledJobSkipped, nil
	}
	if core.IsHeartbeatCronJob(job) {
		remove := func(queue []QueuedItem) []QueuedItem {
			kept := queue[:0]
			for _, queued := range queue {
				if queued.QueueKey != nil && *queued.QueueKey == *queueKey {
					if queued.Done != nil {
						queued.Done <- TurnSettle{Kind: TurnWithdrawn, Text: QueuedPromptDeleted}
						close(queued.Done)
					}
					continue
				}
				kept = append(kept, queued)
			}
			return kept
		}
		w.Core.Steering = remove(w.Core.Steering)
		w.Core.FollowUp = remove(w.Core.FollowUp)
	}
	w.Core.Enqueue(lane, item)
	w.Mu.Unlock()
	w.signalStateChanged()
	select {
	case w.Work <- struct{}{}:
	default:
	}
	w.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: "scheduled_job_fire"})
	select {
	case settle := <-item.Done:
		switch settle.Kind {
		case TurnCompleted, TurnAborted:
			return ScheduledJobRan, nil
		case TurnWithdrawn:
			return ScheduledJobSkipped, nil
		case TurnFailed:
			return ScheduledJobSkipped, errors.New(settle.Text)
		default:
			return ScheduledJobSkipped, fmt.Errorf("unknown turn settle: %d", settle.Kind)
		}
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return ScheduledJobSkipped, nil
		}
		if w.withdrawScheduledItem(func(item QueuedItem) bool {
			return item.AdmissionID != nil && *item.AdmissionID == admissionID
		}) {
			return ScheduledJobSkipped, ctx.Err()
		}
		w.Mu.Lock()
		_, running := w.Core.RunningAdmissionIDs[admissionID]
		cancel := w.turnCancel
		w.Mu.Unlock()
		if running && cancel != nil {
			cancel()
			<-item.Done
		}
		return ScheduledJobSkipped, ctx.Err()
	}
}

func (w *Worker) withdrawScheduledItem(matches func(QueuedItem) bool) bool {
	w.Mu.Lock()
	removed := false
	remove := func(queue []QueuedItem) []QueuedItem {
		kept := queue[:0]
		for _, item := range queue {
			if matches(item) {
				removed = true
				if item.Done != nil {
					item.Done <- TurnSettle{Kind: TurnWithdrawn, Text: QueuedPromptDeleted}
					close(item.Done)
				}
				continue
			}
			kept = append(kept, item)
		}
		return kept
	}
	w.Core.Steering = remove(w.Core.Steering)
	w.Core.FollowUp = remove(w.Core.FollowUp)
	w.clearWithdrawnProgressNoteLocked()
	w.Mu.Unlock()
	if removed {
		w.signalStateChanged()
		w.checkpointQueueRecovery(QueueCheckpoint{Operation: "withdraw_scheduled_job"})
	}
	return removed
}

func (w *Worker) BeginDispatch(dispatch core.AgentCronDispatch) func() {
	w.scheduledDispatches.Store(dispatch.ID, struct{}{})
	return func() { w.scheduledDispatches.Delete(dispatch.ID) }
}

func (w *Worker) RemoveQueuedHeartbeat(job core.AgentCronJob, route HeartbeatInboxRoute) {
	if !core.IsHeartbeatCronJob(job) {
		return
	}
	if route != nil {
		route.WithdrawHeartbeat(job.ID)
	}
	key := "heartbeat:" + job.ID
	if !w.withdrawScheduledItem(func(item QueuedItem) bool {
		return item.QueueKey != nil && *item.QueueKey == key
	}) {
		return
	}
	w.checkpointQueueRecovery(QueueCheckpoint{Operation: "remove_queued_heartbeat"})
}

func (w *Worker) OnScheduledJobError(job core.AgentCronJob, err error) {
	log.Printf("scheduled job %s failed: %v", job.ID, err)
}

func (w *Worker) NowMillis() uint64 { return core.NowMillis() }
