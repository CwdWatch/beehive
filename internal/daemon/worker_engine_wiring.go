package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"
	"weak"

	"github.com/csmoke66/beehive/internal/core"
)

// EngineCallbacks are the worker-owned hooks installed on a session engine.
type EngineCallbacks struct {
	SessionValid         func() error
	AutonomousAdmission  func(string, uint64) error
	AutonomousQueuePurge func() error
	GoalAdmissionProbe   func() bool
	GoalAdmission        func(any) error
	GoalQueuePurge       func() error
	LateAgentMessage     func(string, string)
	RegisteredJobsProbe  func() bool
	SummaryDelta         func(string)
	RefinementCompletion func(RefinementPending)
	KernelNotice         func(core.KernelNotice) error
	BashConsumed         func(core.BashConsumedNotice) error
	BashSettled          func()
	ProgressNote         func(string, uint64)
	PersistQuotaEntry    func(string, string, json.RawMessage) error
	PersistModelUsage    func(string, core.ModelUsage) error
}

// EngineWiring contains the worker-owned operations captured by engine callbacks.
// Implementations perform the corresponding queue, event, journal, or store operation.
type EngineWiring struct {
	SessionValid         func() error
	AutonomousAdmission  func(string, uint64) error
	AutonomousQueuePurge func() error
	GoalAdmissionProbe   func() bool
	GoalAdmission        func(any) error
	GoalQueuePurge       func() error
	LateAgentMessage     func(string, string)
	RegisteredJobsProbe  func() bool
	SummaryDelta         func(string)
	RefinementCompletion func(RefinementPending)
	SessionClosed        func() bool
	InboxEnabled         func() bool
	AdmitInboxNotice     func(core.KernelNotice) (bool, error)
	AdmitKernelNotice    func(core.KernelNotice) error
	WithdrawBashNotice   func(core.BashConsumedNotice) error
	BashSettled          func()
	ProgressNote         func(string, uint64)
	PersistQuotaEntry    func(string, string, json.RawMessage) error
	PersistModelUsage    func(string, core.ModelUsage) error
}

// WireAgentEngine installs the worker-owned routing seams on a newly built engine.
// Inbox notices fall back to a full kernel notice if inbox admission races retirement.
type workerCallbackRegistrar interface {
	SetWorkerCallbacks(EngineCallbacks)
}

func WireAgentEngine(engine workerCallbackRegistrar, wiring EngineWiring) {
	callbacks := EngineCallbacks{
		SessionValid:         wiring.SessionValid,
		AutonomousAdmission:  wiring.AutonomousAdmission,
		AutonomousQueuePurge: wiring.AutonomousQueuePurge,
		GoalAdmissionProbe:   wiring.GoalAdmissionProbe,
		GoalAdmission:        wiring.GoalAdmission,
		GoalQueuePurge:       wiring.GoalQueuePurge,
		LateAgentMessage:     wiring.LateAgentMessage,
		RegisteredJobsProbe:  wiring.RegisteredJobsProbe,
		SummaryDelta:         wiring.SummaryDelta,
		RefinementCompletion: wiring.RefinementCompletion,
		BashSettled:          wiring.BashSettled,
		ProgressNote:         wiring.ProgressNote,
		PersistQuotaEntry:    wiring.PersistQuotaEntry,
		PersistModelUsage:    wiring.PersistModelUsage,
	}
	callbacks.KernelNotice = func(notice core.KernelNotice) error {
		if wiring.SessionValid != nil {
			if err := wiring.SessionValid(); err != nil {
				return err
			}
		}
		if wiring.SessionClosed != nil && wiring.SessionClosed() {
			return nil
		}
		if wiring.InboxEnabled != nil && wiring.InboxEnabled() && wiring.AdmitInboxNotice != nil {
			admitted, err := wiring.AdmitInboxNotice(notice)
			if err != nil {
				return err
			}
			if admitted {
				return nil
			}
		}
		if (wiring.SessionClosed == nil || !wiring.SessionClosed()) && wiring.AdmitKernelNotice != nil {
			return wiring.AdmitKernelNotice(notice)
		}
		return nil
	}
	callbacks.BashConsumed = func(notice core.BashConsumedNotice) error {
		if wiring.SessionValid != nil {
			if err := wiring.SessionValid(); err != nil {
				return err
			}
		}
		if wiring.WithdrawBashNotice != nil {
			return wiring.WithdrawBashNotice(notice)
		}
		return nil
	}
	engine.SetWorkerCallbacks(callbacks)
}

type WiredAgentEngine struct {
	mu        sync.RWMutex
	callbacks EngineCallbacks
}

// SetWorkerCallbacks atomically installs the queue and event hooks owned by the worker.
func (e *WiredAgentEngine) SetWorkerCallbacks(callbacks EngineCallbacks) {
	e.mu.Lock()
	e.callbacks = callbacks
	e.mu.Unlock()
}

// WorkerCallbacks returns a snapshot so callback invocation never holds the engine lock.
func (e *WiredAgentEngine) WorkerCallbacks() EngineCallbacks {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.callbacks
}

func workerGoalAdmission(workerRef weak.Pointer[Worker], engineRef weak.Pointer[AgentSessionEngine], generation uint64) func(any) error {
	return func(value any) error {
		work, ok := value.(GoalTurnEndWork)
		if !ok {
			return errors.New("invalid goal continuation")
		}
		worker := workerRef.Value()
		if worker == nil {
			err := errors.New("worker unavailable for goal continuation")
			if work.Rollback != nil {
				err = errors.Join(err, work.Rollback())
			}
			if live := engineRef.Value(); live != nil && !live.SessionIsClosed() {
				live.ReleaseGoalWorkContinuation(work)
			}
			return err
		}
		if err := worker.checkEngineAdmissionGeneration(generation); err != nil {
			if work.DeferRollback != nil {
				work.DeferRollback()
			} else {
				ReleaseGoalContinuationHandle(work.PendingHandle)
			}
			return err
		}
		err := worker.admitGoalFollowUp(generation, work)
		if errors.Is(err, errEngineSessionReplaced) {
			if work.DeferRollback != nil {
				work.DeferRollback()
			} else {
				ReleaseGoalContinuationHandle(work.PendingHandle)
			}
			return err
		}
		if err != nil && work.Rollback != nil {
			err = errors.Join(err, work.Rollback())
		}
		if live := engineRef.Value(); live != nil && !live.SessionIsClosed() {
			live.ReleaseGoalWorkContinuation(work)
		}
		return err
	}
}

// workerEngineWiring binds Rust's worker-owned callback seams to the existing
// worker queue, recovery journal, event pump, inbox, and scheduled-job store.
func (w *Worker) workerEngineWiring(engine *AgentSessionEngine) EngineWiring {
	engineRef := weak.Make(engine)
	workerRef := weak.Make(w)
	refineCore := &RefinementCore{}
	generation := w.replacementGeneration.Load()
	return EngineWiring{
		SessionValid: func() error {
			worker := workerRef.Value()
			if worker == nil {
				return errors.New("worker is unavailable")
			}
			return worker.checkEngineAdmissionGeneration(generation)
		},
		PersistModelUsage: func(sessionID string, usage core.ModelUsage) error {
			worker := workerRef.Value()
			if worker == nil {
				return errors.New("worker is unavailable while recording model usage")
			}
			data, err := json.Marshal(usage)
			if err != nil {
				return err
			}
			if err := worker.checkEngineAdmissionGeneration(generation); err != nil {
				return err
			}
			loop, release := worker.acquireSessionLoop()
			defer release()
			return loop.Do(context.Background(), func(session *SessionCore) error {
				if err := worker.checkEngineAdmissionGeneration(generation); err != nil {
					return err
				}
				if session == nil || session.Store == nil {
					return errors.New("session store not created")
				}
				store := session.Store
				if store.Path != "" && store.SessionID() != sessionID {
					return errors.New("session changed while recording model usage")
				}
				_, err := store.persistEntryOrdered("custom", map[string]json.RawMessage{"customType": mustJSON(core.ModelUsageCustomType), "data": data}, []string{"customType", "data"}, NowISO())
				return err
			})
		},
		PersistQuotaEntry: func(path, kind string, data json.RawMessage) error {
			worker := workerRef.Value()
			if worker == nil {
				return errors.New("worker is unavailable while recording quota state")
			}
			if err := worker.checkEngineAdmissionGeneration(generation); err != nil {
				return err
			}
			loop, release := worker.acquireSessionLoop()
			defer release()
			return loop.Do(context.Background(), func(session *SessionCore) error {
				if err := worker.checkEngineAdmissionGeneration(generation); err != nil {
					return err
				}
				if session == nil || session.Store == nil || session.Store.Path != path {
					return errors.New("session changed while recording quota state")
				}
				_, err := session.Store.persistEntryOrdered("custom", map[string]json.RawMessage{"customType": mustJSON(kind), "data": data}, []string{"customType", "data"}, NowISO())
				return err
			})
		},
		AutonomousAdmission: func(text string, epoch uint64) error {
			if worker := workerRef.Value(); worker != nil {
				return worker.admitAutonomousFollowUp(generation, text, func() bool {
					live := engineRef.Value()
					return live != nil && live.autonomousContinuation != nil && live.autonomousContinuation.validEpoch(epoch)
				})
			}
			return fmt.Errorf("worker is unavailable")
		},
		AutonomousQueuePurge: func() error {
			worker := workerRef.Value()
			if worker == nil {
				return errors.New("worker unavailable for autonomous withdrawal")
			}
			if err := worker.lockEngineAdmission(generation); err != nil {
				return err
			}
			defer worker.recoveryMu.Unlock()
			loop, release := worker.acquireSessionLoop()
			defer release()
			return loop.Do(context.Background(), func(session *SessionCore) error {
				if session == nil {
					return errors.New("session unavailable for autonomous withdrawal")
				}
				var ids []string
				for _, lane := range [][]QueuedItem{session.steeringItems(), session.followUpItems()} {
					for _, item := range lane {
						if item.QueueKey != nil && *item.QueueKey == AutonomousQueueKey && item.InputID != "" {
							ids = append(ids, item.InputID)
						}
					}
				}
				if worker.mailbox != nil {
					if err := worker.mailbox.WithdrawMany(ids); err != nil {
						return fmt.Errorf("persist autonomous withdrawal: %w", err)
					}
				}
				steering := removeQueueKey(append([]QueuedItem(nil), session.steeringItems()...), AutonomousQueueKey)
				followUp := removeQueueKey(append([]QueuedItem(nil), session.followUpItems()...), AutonomousQueueKey)
				if worker.mailbox == nil && worker.recoveryJournal != nil {
					busy := session.Busy || len(steering) != 0 || len(followUp) != 0
					if err := worker.recordInboxQueue(worker.recoveryJournal, "queue_purged", busy, steering, followUp); err != nil {
						return err
					}
				}
				session.setQueues(steering, followUp)
				worker.clearWithdrawnProgressNoteLocked()
				return nil
			})
		},
		GoalAdmissionProbe: func() bool {
			worker := workerRef.Value()
			if worker == nil {
				return false
			}
			snapshot := worker.coreSnapshot()
			return snapshot.QueuedInputSuspended || snapshot.SteeringCount != 0 || snapshot.FollowUpCount != 0
		},
		GoalAdmission: workerGoalAdmission(workerRef, engineRef, generation),
		GoalQueuePurge: func() error {
			worker := workerRef.Value()
			if worker == nil {
				return errors.New("worker unavailable for goal withdrawal")
			}
			if err := worker.lockEngineAdmission(generation); err != nil {
				return err
			}
			defer worker.recoveryMu.Unlock()
			loop, release := worker.acquireSessionLoop()
			defer release()
			return loop.Do(context.Background(), func(session *SessionCore) error {
				if session == nil {
					return errors.New("session unavailable for goal withdrawal")
				}
				var ids []string
				for _, lane := range [][]QueuedItem{session.steeringItems(), session.followUpItems()} {
					for _, item := range lane {
						if isGoalContextItem(item) && item.InputID != "" {
							ids = append(ids, item.InputID)
						}
					}
				}
				if worker.mailbox != nil {
					if err := worker.mailbox.WithdrawMany(ids); err != nil {
						return fmt.Errorf("persist goal withdrawal: %w", err)
					}
				}
				steering := removeGoalContextItems(append([]QueuedItem(nil), session.steeringItems()...))
				followUp := removeGoalContextItems(append([]QueuedItem(nil), session.followUpItems()...))
				var checkpointErr error
				if journal := worker.recoveryJournal; journal != nil {
					busy := session.Busy || len(steering) != 0 || len(followUp) != 0
					checkpointErr = worker.recordInboxQueue(journal, "queue_purged", busy, steering, followUp)
				}
				if checkpointErr == nil || worker.mailbox != nil {
					session.setQueues(steering, followUp)
					worker.clearWithdrawnProgressNoteLocked()
				}
				return checkpointErr
			})
		},
		LateAgentMessage: func(toolCallID, message string) {
			var payload any
			var raw json.RawMessage
			if json.Valid([]byte(message)) {
				raw = json.RawMessage(message)
				payload = raw
			} else {
				payload = message
			}
			if worker := workerRef.Value(); worker != nil {
				worker.emitEngineWorkerEvent(map[string]any{"type": "ipython_sent_agent_message", "toolCallId": toolCallID, "message": payload})
			}
		},
		RegisteredJobsProbe: func() bool {
			worker := workerRef.Value()
			if worker == nil {
				return true
			}
			activeID := worker.coreSnapshot().ActiveSessionID
			live := engineRef.Value()
			if live == nil {
				return true
			}
			jobs, err := listEngineScheduledJobs(live.config.CronStore)
			if err != nil {
				return true
			}
			for _, job := range jobs {
				if job.ActiveSessionID == activeID && (job.Status == core.JobStatusActive || job.Status == core.JobStatusPaused) {
					return true
				}
			}
			return false
		},
		SummaryDelta: func(delta string) {
			if worker := workerRef.Value(); worker != nil {
				worker.emitEngineWorkerEvent(CompactionSummaryDeltaEvent(delta))
			}
		},
		RefinementCompletion: func(pending RefinementPending) {
			worker := workerRef.Value()
			if worker == nil {
				return
			}
			snapshot := worker.coreSnapshot()
			if snapshot.storeSlot == nil {
				return
			}
			origin := &RefinementOrigin{SessionID: snapshot.SessionID, Generation: snapshot.Generation}
			refineCore.mu.Lock()
			refineCore.Origin = origin
			refineCore.mu.Unlock()
			CompletionSink(context.Background(), refineCore, worker, pending)
		},
		SessionClosed: func() bool {
			live := engineRef.Value()
			return live == nil || live.SessionIsClosed()
		},
		InboxEnabled: func() bool {
			live := engineRef.Value()
			return live != nil && inbox_enabled(live.CWD(), live.config.AgentDir)
		},
		AdmitInboxNotice: func(notice core.KernelNotice) (bool, error) {
			live := engineRef.Value()
			if live == nil {
				return false, nil
			}
			inbox := live.Inbox()
			fields, ok := core.InboxNoticeFields(notice)
			if inbox == nil || !ok {
				return false, nil
			}
			worker := workerRef.Value()
			if worker == nil {
				return false, nil
			}
			_, err := worker.admitInboxNoticeForGeneration(live, inbox, fields, LaneSteering, live.SessionIsClosed, false, &generation)
			return err == nil, err
		},
		AdmitKernelNotice: func(notice core.KernelNotice) error {
			if live, worker := engineRef.Value(), workerRef.Value(); live != nil && worker != nil {
				return worker.admitKernelNotice(generation, notice, live)
			}
			return nil
		},
		BashSettled: func() {
			// The kernel reader calls this even when there is no completion notice.
			// Queue the refresh; never enter the session loop from this callback.
			if worker := workerRef.Value(); worker != nil && worker.checkEngineAdmissionGeneration(generation) == nil {
				worker.PushRosterDelta()
			}
		},
		WithdrawBashNotice: func(notice core.BashConsumedNotice) error {
			if live, worker := engineRef.Value(), workerRef.Value(); live != nil && worker != nil {
				if err := worker.checkEngineAdmissionGeneration(generation); err != nil {
					return err
				}
				return worker.withdrawBashCompletion(generation, live.Inbox(), live, notice)
			}
			return nil
		},
		ProgressNote: func(message string, timestamp uint64) {
			if worker := workerRef.Value(); worker != nil {
				worker.emitEngineWorkerEvent(map[string]any{"type": "rlm_progress_note", "message": message, "timestamp": timestamp})
			}
		},
	}
}

func removeQueueKey(items []QueuedItem, key string) []QueuedItem {
	kept := items[:0]
	for _, item := range items {
		if item.QueueKey == nil || *item.QueueKey != key {
			kept = append(kept, item)
		}
	}
	return kept
}

func removeGoalContextItems(items []QueuedItem) []QueuedItem {
	kept := items[:0]
	for _, item := range items {
		if !isGoalContextItem(item) {
			kept = append(kept, item)
		}
	}
	return kept
}

func (w *Worker) emitEngineWorkerEvent(value any) {
	if w == nil {
		return
	}
	frame, err := json.Marshal(value)
	if err != nil {
		log.Printf("encode worker engine event: %v", err)
		return
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	err = loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || w.Events == nil {
			return errors.New("session event pump unavailable")
		}
		return w.enqueueSessionEventLocked(session, frame)
	})
	if err != nil {
		log.Printf("sequence worker engine event: %v", err)
	}
}

func (w *Worker) EmitRefinementRow(ctx context.Context, sessionID, generation string, row json.RawMessage) {
	if err := ctx.Err(); err != nil {
		return
	}
	var entry SessionStoreEntry
	if json.Unmarshal(row, &entry) != nil || entry.Type == "" {
		return
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	err := loop.Do(ctx, func(session *SessionCore) error {
		if session == nil || session.Store == nil || session.Store.Header.ID != sessionID || session.Generation != generation {
			return nil
		}
		start := len(session.Store.Entries)
		fields := entry.Fields
		if fields == nil {
			fields = make(map[string]json.RawMessage)
		}
		timestamp := entry.Timestamp
		if timestamp == "" {
			timestamp = NowISO()
		}
		session.Store.AppendEntry(entry.Type, fields, timestamp)
		return session.Store.PersistAppended(start)
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Printf("persist refinement row for session %s: %v", sessionID, err)
	}
}

func (w *Worker) EmitRefinementEvent(ctx context.Context, sessionID, generation string, event json.RawMessage) {
	if err := ctx.Err(); err != nil {
		return
	}
	var payload any
	if err := json.Unmarshal(event, &payload); err != nil {
		log.Printf("decode refinement event for session %s: %v", sessionID, err)
		return
	}
	frame, err := json.Marshal(payload)
	if err != nil {
		log.Printf("encode refinement event for session %s: %v", sessionID, err)
		return
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	err = loop.Do(ctx, func(session *SessionCore) error {
		if session == nil || session.Store == nil || session.Store.Header.ID != sessionID || session.Generation != generation || w.Events == nil {
			return nil
		}
		return w.enqueueSessionEventLocked(session, frame)
	})
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			log.Printf("sequence refinement event for session %s: %v", sessionID, err)
		}
		return
	}
}

func listEngineScheduledJobs(configured any) ([]core.AgentCronJob, error) {
	switch jobs := configured.(type) {
	case *ScheduledJobs:
		return jobs.List()
	case KernelCronWiring:
		return jobs.Store.List()
	case *KernelCronWiring:
		if jobs != nil {
			return jobs.Store.List()
		}
	case ScheduledJobStore:
		return jobs.List()
	}
	return nil, nil
}

func (w *Worker) installWorkerEngineWiring(engine *AgentSessionEngine) {
	WireAgentEngine(engine, w.workerEngineWiring(engine))
}

// PushRosterDelta requests one coalesced worker_roster_delta publication.
// refreshAgentMessageIdentity updates the messaging host before the next turn can use it.
func (w *Worker) refreshAgentMessageIdentity() {
	engine, ok := w.Engine.(*AgentSessionEngine)
	if !ok {
		return
	}
	snapshot := w.coreSnapshot()
	store := snapshot.storeSnapshot()
	if store == nil {
		return
	}
	facts := snapshot.summary
	summary := map[string]any{
		"sessionId": store.SessionID, "activeSessionId": snapshot.ActiveSessionID,
		"sessionFile": store.Path, "cwd": snapshot.CWD, "runtimeKind": snapshot.RuntimeKind, "rlmDepth": facts.rlmDepth,
	}
	for key, value := range map[string]*string{
		"parentActiveSessionId": facts.parentActiveSessionID, "parentSessionId": facts.parentSessionID, "rlmChildId": facts.rlmChildID,
	} {
		if value != nil {
			summary[key] = *value
		}
	}
	if store.HasParentPath {
		summary["parentSessionPath"] = store.ParentPath
	}
	if store.HasName {
		summary["sessionName"] = store.Name
	}
	engine.SetSessionSummary(summary)
}

func (w *Worker) PushRosterDelta() {
	w.rosterPushes.Push()
}

// publishRosterDelta sends the current summary to the supervisor; the embedded counter is the
// pre-stamp value, so every sequence stamped before the snapshot is at or below it.
func (w *Worker) publishRosterDelta() {
	token, instance, socket := w.Config.Token, w.Config.WorkerInstanceID, w.Config.SupervisorSocketPath
	if token == "" || socket == "" {
		return
	}
	sequence := w.rosterDeltaSequence.Load()
	summary, ok := w.publishedSessionSummary()
	if !ok {
		return
	}
	stamped := w.rosterDeltaSequence.Add(1)
	summary.RosterDeltaSequence = &sequence
	summary.WorkerInstanceID = &instance
	command := map[string]any{"type": "worker_roster_delta", "workerToken": token, "summary": summary, "sequence": stamped, "workerInstanceId": instance}
	_, _ = NewSupervisorLink(socket).Request(command, 10*time.Second)
}
