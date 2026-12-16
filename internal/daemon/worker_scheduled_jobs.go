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
	snapshot := w.coreSnapshot()
	return SessionJobBinding{AgentDir: w.Config.AgentDir, ActiveSessionID: snapshot.ActiveSessionID, Cwd: snapshot.CWD, SessionID: snapshot.SessionID, SessionFile: snapshot.SessionFilePath}
}

func (w *Worker) bindCurrentStoreArtifact() bool {
	if w.scheduled == nil {
		return false
	}
	snapshot := w.coreSnapshot()
	if snapshot.storeSlot == nil {
		return false
	}
	return RegisterSessionJobArtifact(w.scheduled.Store(), snapshot.SessionFilePath, snapshot.SessionID, w.Config.AgentDir)
}

func (w *Worker) runtimeKind() string { return w.coreSnapshot().RuntimeKind }

func (w *Worker) Activity() core.HeartbeatSessionActivity {
	snapshot := w.coreSnapshot()
	return core.HeartbeatSessionActivity{
		IsStreaming:           snapshot.Busy,
		IsCompacting:          snapshot.Compacting,
		IsRetrying:            snapshot.Retrying,
		IsBashRunning:         snapshot.userBash != nil && snapshot.userBash.IsRunning(),
		HasPendingSessionWork: snapshot.HasPendingWork,
		UnfinishedActionCount: snapshot.SteeringCount + snapshot.FollowUpCount,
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
	generation := w.coreSnapshot().Generation
	if w.PersistedTargetGone(job) {
		return ScheduledJobSkipped, nil
	}
	if job.Source != nil && *job.Source == goalBackoffWakeSource {
		// The alarm is a request to recheck the goal, not user input. A
		// turn already in progress will make its own check when it ends.
		engine, ok := w.Engine.(*AgentSessionEngine)
		if !ok || job.Status != core.JobStatusActive {
			return ScheduledJobSkipped, nil
		}
		admission := engine.captureGoalAdmission()
		snapshot := w.coreSnapshot()
		if snapshot.Generation != generation || snapshot.Busy || snapshot.Compacting || snapshot.ShutdownRequested || !snapshot.Created {
			return ScheduledJobSkipped, nil
		}
		return ScheduledJobRan, engine.retryTimedGoal(ctx, admission)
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
	loop, release := w.acquireSessionLoop()
	defer release()
	var admitted, duplicate bool
	var replaced []QueuedItem
	err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || !session.Created || session.ShutdownRequested || job.Status != core.JobStatusActive || session.Generation != generation || session.Store == nil || session.Store.Header.ID != job.SessionID || !SameSessionFile(session.Store.Path, job.SessionFile) {
			return nil
		}
		if w.mailbox != nil && w.mailbox.Has(admissionID) {
			duplicate = true
			return nil
		}
		steering, followUp := append([]QueuedItem(nil), session.steeringItems()...), append([]QueuedItem(nil), session.followUpItems()...)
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
			steering, followUp = remove(steering), remove(followUp)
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
				return fmt.Errorf("persist scheduled fire: %w", err)
			}
		}
		if lane == LaneSteering {
			steering = EnqueuePriority(steering, item)
		} else {
			followUp = EnqueuePriority(followUp, item)
		}
		if journal := w.recoveryJournal; journal != nil && w.mailbox == nil {
			if err := w.recordInboxQueue(journal, "scheduled_job_fire", true, steering, followUp); err != nil {
				return fmt.Errorf("persist scheduled fire: %w", err)
			}
		}
		session.setQueues(steering, followUp)
		admitted = true
		close(w.stateChanged)
		w.stateChanged = make(chan struct{})
		return nil
	})
	w.recoveryMu.Unlock()
	if err != nil {
		return ScheduledJobSkipped, err
	}
	if duplicate {
		return ScheduledJobRan, nil
	}
	if !admitted {
		return ScheduledJobSkipped, nil
	}
	for _, queued := range replaced {
		if queued.Done != nil {
			queued.Done <- TurnSettle{Kind: TurnWithdrawn, Text: QueuedPromptDeleted}
			close(queued.Done)
		}
	}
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
		removed, err := w.withdrawScheduledItem(scheduledQueueSelector{admissionID: admissionID, generation: &generation})
		if err != nil {
			return ScheduledJobSkipped, err
		}
		if removed {
			return ScheduledJobSkipped, ctx.Err()
		}
		var running bool
		var cancel context.CancelFunc
		if err := loop.Do(context.Background(), func(session *SessionCore) error {
			if session != nil && session.Generation == generation {
				_, running = session.RunningAdmissionIDs[admissionID]
				cancel = w.turnCancel
			}
			return nil
		}); err != nil {
			return ScheduledJobSkipped, err
		}
		if running && cancel != nil {
			cancel()
			<-item.Done
		}
		return ScheduledJobSkipped, ctx.Err()
	}
}

type scheduledQueueSelector struct {
	admissionID, queueKey string
	generation            *string
}

func (w *Worker) withdrawScheduledItem(selector scheduledQueueSelector) (bool, error) {
	w.recoveryMu.Lock()
	loop, release := w.acquireSessionLoop()
	defer release()
	var removed bool
	var completions []chan TurnSettle
	err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || (selector.generation != nil && session.Generation != *selector.generation) {
			return nil
		}
		matches := func(item QueuedItem) bool {
			return selector.admissionID != "" && item.AdmissionID != nil && *item.AdmissionID == selector.admissionID || selector.queueKey != "" && item.QueueKey != nil && *item.QueueKey == selector.queueKey
		}
		if w.mailbox != nil {
			var ids []string
			for _, lane := range [][]QueuedItem{session.steeringItems(), session.followUpItems()} {
				for _, item := range lane {
					if matches(item) && item.InputID != "" {
						ids = append(ids, item.InputID)
					}
				}
			}
			if err := w.mailbox.WithdrawMany(ids); err != nil {
				return fmt.Errorf("persist scheduled withdrawal: %w", err)
			}
		}
		remove := func(queue []QueuedItem) []QueuedItem {
			kept := queue[:0]
			for _, item := range queue {
				if matches(item) {
					removed = true
					if item.Done != nil {
						completions = append(completions, item.Done)
					}
					continue
				}
				kept = append(kept, item)
			}
			return kept
		}
		session.setQueue(LaneSteering, remove(session.steeringItems()))
		session.setQueue(LaneFollowUp, remove(session.followUpItems()))
		w.clearWithdrawnProgressNoteLocked()
		if removed {
			close(w.stateChanged)
			w.stateChanged = make(chan struct{})
		}
		return nil
	})
	w.recoveryMu.Unlock()
	if err != nil {
		return false, err
	}
	for _, done := range completions {
		done <- TurnSettle{Kind: TurnWithdrawn, Text: QueuedPromptDeleted}
		close(done)
	}
	if removed {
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
	removed, err := w.withdrawScheduledItem(scheduledQueueSelector{queueKey: key})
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
