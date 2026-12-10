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
	changeMu   sync.RWMutex
	onChange   func()
	listenOnce sync.Once
}

func (s *workerCronJobStore) SetHeartbeatChangeHandler(handler func()) {
	s.changeMu.Lock()
	s.onChange = handler
	s.changeMu.Unlock()
	s.listenOnce.Do(func() {
		s.AgentCronJobStore.OnHeartbeatChange(func() {
			s.changeMu.RLock()
			handler := s.onChange
			s.changeMu.RUnlock()
			if handler != nil {
				handler()
			}
		})
	})
}

type workerScheduledJobs struct {
	jobs  *ScheduledJobs
	store *workerCronJobStore
	hooks *QueueHooks
}

func (s *workerScheduledJobs) Store() *workerCronJobStore { return s.store }
func (s *workerScheduledJobs) Wake()                      { s.jobs.Wake() }
func (s *workerScheduledJobs) RemoveQueuedHeartbeatFollowUp(job core.AgentCronJob) error {
	return s.hooks.RemoveQueuedHeartbeat(job)
}

func (w *Worker) sessionJobBinding() SessionJobBinding {
	w.lockCore()
	defer w.unlockCore()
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
	w.lockCore()
	defer w.unlockCore()
	if w.Core == nil {
		return &SessionCore{}
	}
	return &SessionCore{ActiveSessionID: w.Core.ActiveSessionID, Store: w.Core.Store, CWD: w.Core.CWD, RuntimeKind: w.Core.RuntimeKind}
}

func (w *Worker) runtimeKind() string {
	w.lockCore()
	defer w.unlockCore()
	if w.Core == nil {
		return ""
	}
	return w.Core.RuntimeKind
}

func (w *Worker) Activity() core.HeartbeatSessionActivity {
	w.lockCore()
	defer w.unlockCore()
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
		UnfinishedActionCount: len(coreState.steeringItems()) + len(coreState.followUpItems()),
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

func (w *Worker) QueueScheduledFire(ctx context.Context, job core.AgentCronJob, dispatchID string) (ScheduledJobOutcome, error) {
	if w.PersistedTargetGone(job) {
		return ScheduledJobSkipped, nil
	}
	message := job.Prompt
	var customMessage json.RawMessage
	var preview, queueKey *string
	lane := LaneFollowUp
	jobID := job.ID
	if dispatchID == "" {
		dispatchID = uuid.NewString()
	}
	admissionID := "scheduled:" + dispatchID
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
		InputID:       admissionID,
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
	w.recoveryMu.Lock()
	w.lockCore()
	if !w.Core.Created || w.Core.ShutdownRequested || job.Status != core.JobStatusActive {
		w.unlockCore()
		w.recoveryMu.Unlock()
		return ScheduledJobSkipped, nil
	}
	if w.mailbox != nil && w.mailbox.Has(admissionID) {
		w.unlockCore()
		w.recoveryMu.Unlock()
		return ScheduledJobRan, nil
	}
	steering := append([]QueuedItem(nil), w.Core.steeringItems()...)
	followUp := append([]QueuedItem(nil), w.Core.followUpItems()...)
	var replaced []QueuedItem
	if core.IsHeartbeatCronJob(job) {
		remove := func(queue []QueuedItem) []QueuedItem {
			kept := queue[:0]
			for _, queued := range queue {
				if queued.QueueKey != nil && *queued.QueueKey == *queueKey {
					replaced = append(replaced, queued)
					continue
				}
				kept = append(kept, queued)
			}
			return kept
		}
		steering = remove(steering)
		followUp = remove(followUp)
	}
	if w.mailbox != nil {
		var ids []string
		for _, old := range replaced {
			if old.InputID != "" {
				ids = append(ids, old.InputID)
			}
		}
		data, err := json.Marshal(queueLaneRecords([]QueuedItem{item})[0])
		if err == nil {
			input := core.Input{ID: item.InputID, Kind: "queue", Lane: lane.String(), Message: data}
			err = w.mailbox.AcceptReplacing(&input, ids)
		}
		if err != nil {
			w.unlockCore()
			w.recoveryMu.Unlock()
			return ScheduledJobSkipped, fmt.Errorf("persist scheduled fire: %w", err)
		}
	}
	if lane == LaneSteering {
		steering = EnqueuePriority(steering, item)
	} else {
		followUp = EnqueuePriority(followUp, item)
	}
	if journal := w.recoveryJournal; journal != nil && w.mailbox == nil {
		if err := w.recordInboxQueue(journal, "scheduled_job_fire", true, steering, followUp); err != nil {
			w.unlockCore()
			w.recoveryMu.Unlock()
			return ScheduledJobSkipped, fmt.Errorf("persist scheduled fire: %w", err)
		}
	}
	w.Core.setQueues(steering, followUp)
	for _, queued := range replaced {
		if queued.Done != nil {
			queued.Done <- TurnSettle{Kind: TurnWithdrawn, Text: QueuedPromptDeleted}
			close(queued.Done)
		}
	}
	w.unlockCore()
	w.recoveryMu.Unlock()
	w.signalStateChanged()
	select {
	case w.Work <- struct{}{}:
	default:
	}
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
			// The admitted item remains queued or running after this deadline.
			return ScheduledJobRan, nil
		}
		removed, err := w.withdrawScheduledItem(func(item QueuedItem) bool {
			return item.AdmissionID != nil && *item.AdmissionID == admissionID
		})
		if err != nil {
			return ScheduledJobSkipped, err
		}
		if removed {
			return ScheduledJobSkipped, ctx.Err()
		}
		w.lockCore()
		_, running := w.Core.RunningAdmissionIDs[admissionID]
		cancel := w.turnCancel
		w.unlockCore()
		if running && cancel != nil {
			cancel()
			<-item.Done
		}
		return ScheduledJobSkipped, ctx.Err()
	}
}

func (w *Worker) withdrawScheduledItem(matches func(QueuedItem) bool) (bool, error) {
	w.recoveryMu.Lock()
	w.lockCore()
	if w.mailbox != nil {
		var ids []string
		for _, lane := range [][]QueuedItem{w.Core.steeringItems(), w.Core.followUpItems()} {
			for _, item := range lane {
				if matches(item) && item.InputID != "" {
					ids = append(ids, item.InputID)
				}
			}
		}
		if err := w.mailbox.WithdrawMany(ids); err != nil {
			w.unlockCore()
			w.recoveryMu.Unlock()
			return false, fmt.Errorf("persist scheduled withdrawal: %w", err)
		}
	}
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
	w.Core.setQueue(LaneSteering, remove(w.Core.steeringItems()))
	w.Core.setQueue(LaneFollowUp, remove(w.Core.followUpItems()))
	w.clearWithdrawnProgressNoteLocked()
	w.unlockCore()
	w.recoveryMu.Unlock()
	if removed {
		w.signalStateChanged()
		if err := w.checkpointQueueRecovery(QueueCheckpoint{Operation: "withdraw_scheduled_job"}); err != nil {
			return removed, err
		}
	}
	return removed, nil
}

func (w *Worker) BeginDispatch(dispatch core.AgentCronDispatch) func() {
	w.scheduledDispatches.Store(dispatch.ID, struct{}{})
	return func() { w.scheduledDispatches.Delete(dispatch.ID) }
}

func (w *Worker) RemoveQueuedHeartbeat(job core.AgentCronJob, route HeartbeatInboxRoute) error {
	if !core.IsHeartbeatCronJob(job) {
		return nil
	}
	if route == w {
		_, err := w.withdrawHeartbeat(job.ID, withdrawAllHeartbeatRows)
		return err
	}
	if route != nil {
		if _, err := route.WithdrawHeartbeat(job.ID); err != nil {
			return err
		}
	}
	key := "heartbeat:" + job.ID
	removed, err := w.withdrawScheduledItem(func(item QueuedItem) bool { return item.QueueKey != nil && *item.QueueKey == key })
	if err != nil {
		return err
	}
	if !removed {
		return nil
	}
	return w.checkpointQueueRecovery(QueueCheckpoint{Operation: "remove_queued_heartbeat"})
}

func (w *Worker) OnScheduledJobError(job core.AgentCronJob, err error) {
	log.Printf("scheduled job %s failed: %v", job.ID, err)
}

func (w *Worker) NowMillis() uint64 { return core.NowMillis() }
