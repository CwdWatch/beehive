package daemon

import (
	"context"
	"encoding/json"
	"log"
	"reflect"
	"sync"
	"sync/atomic"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

const maxDepthStateEntry = "rlm_max_depth_state"

type kernelCronBinding struct{ activeSessionID, sessionID, sessionFile, cwd string }

// PersistMaxDepthState writes the durable setting or parks it for lazy adoption.
func (e *AgentSessionEngine) PersistMaxDepthState(maxDepth uint64) {
	if path := e.SessionFile(); path != nil && *path != "" {
		if persist := e.WorkerCallbacks().PersistQuotaEntry; persist != nil {
			payload, _ := json.Marshal(map[string]uint64{"maxDepth": maxDepth})
			if err := persist(*path, maxDepthStateEntry, payload); err != nil {
				log.Printf("beehive: failed to persist %s: %v", maxDepthStateEntry, err)
			}
			return
		}
	}
	if handles := e.LiveHandles(); handles != nil && handles.Goal.Session != nil {
		payload, _ := json.Marshal(map[string]uint64{"maxDepth": maxDepth})
		handles.GoalPersistenceMu.Lock()
		_, err := handles.Goal.Session.AppendCustomEntry(maxDepthStateEntry, json.RawMessage(payload))
		handles.GoalPersistenceMu.Unlock()
		if err != nil {
			log.Printf("beehive: failed to persist %s: %v", maxDepthStateEntry, err)
		}
		return
	}
	e.pendingMaxDepthMu.Lock()
	value := maxDepth
	e.pendingMaxDepth = &value
	e.pendingMaxDepthMu.Unlock()
}

// SetGlobalRLMMaxDepthWriter installs the settings persistence boundary.
func (e *AgentSessionEngine) SetGlobalRLMMaxDepthWriter(write func(uint64) error) {
	e.wiringMu.Lock()
	e.globalMaxDepthWriter = write
	e.wiringMu.Unlock()
}

// WriteGlobalRLMMaxDepth persists the global default and returns a user-facing failure, if any.
func (e *AgentSessionEngine) WriteGlobalRLMMaxDepth(maxDepth uint64) *string {
	e.wiringMu.RLock()
	write := e.globalMaxDepthWriter
	e.wiringMu.RUnlock()
	if write == nil {
		write = func(depth uint64) error {
			return core.CreateSettingsManager(e.CWD(), e.config.AgentDir).SetRlmMaxDepth(depth)
		}
	}
	if err := write(maxDepth); err != nil {
		message := err.Error()
		return &message
	}
	return nil
}

// FlushPendingMaxDepth appends the value parked before the core session was built.
func (e *AgentSessionEngine) FlushPendingMaxDepth(manager *core.SessionManager) {
	e.pendingMaxDepthMu.Lock()
	pending := e.pendingMaxDepth
	e.pendingMaxDepth = nil
	e.pendingMaxDepthMu.Unlock()
	if pending == nil || manager == nil {
		return
	}
	payload, _ := json.Marshal(map[string]uint64{"maxDepth": *pending})
	if _, err := manager.AppendCustomEntry(maxDepthStateEntry, json.RawMessage(payload)); err != nil {
		log.Printf("beehive: failed to flush pending %s: %v", maxDepthStateEntry, err)
	}
}

// armOneShotWakeJob creates the worker-bound durable wake for goal backoff.
func (e *AgentSessionEngine) armOneShotWakeJob(atMS uint64, source, label, marker string) (string, bool) {
	binding, ok := e.kernelCronBinding()
	if !ok || e.config.CronStore == nil || e.config.CronStore.Store == nil {
		return "", false
	}
	labelCopy := label
	sourceCopy := source
	now := core.NowMillis()
	schedule := "at " + ISOFromUnixMS(atMS)
	if e.config.CronStore.Store == nil {
		return "", false
	}
	job, err := e.config.CronStore.Store.Create(core.CreateAgentCronJobInput{ActiveSessionID: binding.activeSessionID, SessionID: binding.sessionID, SessionFile: binding.sessionFile, Cwd: binding.cwd, Source: &sourceCopy, Label: &labelCopy, Prompt: marker, ScheduleText: schedule, Now: &now})
	if err != nil {
		return "", false
	}
	if hook := e.config.CronStore.MutationHook; hook != nil {
		if err := hook(core.RlmHeartbeatMutation{Job: job}); err != nil {
			return "", false
		}
	}
	return job.ID, true
}

// kernelCronBinding binds cron operations to this worker's active and durable session IDs.
func (e *AgentSessionEngine) kernelCronBinding() (kernelCronBinding, bool) {
	if e.config.SupervisorLink == nil || e.config.SupervisorLink.ActiveSessionID == "" || e.config.CronStore == nil || e.config.CronStore.Store == nil {
		return kernelCronBinding{}, false
	}
	path := e.SessionFile()
	if path == nil || *path == "" {
		return kernelCronBinding{}, false
	}
	header, ok := core.ReadSessionHeader(*path)
	if !ok || header.ID == "" {
		return kernelCronBinding{}, false
	}
	return kernelCronBinding{activeSessionID: e.config.SupervisorLink.ActiveSessionID, sessionID: header.ID, sessionFile: *path, cwd: e.lifecycle.CWD()}, true
}

// ScheduleGoalBackoffWake replaces the one-shot wake for the current no-progress window.
func (e *AgentSessionEngine) ScheduleGoalBackoffWake(wakeAtMS uint64) (string, bool) {
	e.CancelGoalBackoffWake()
	label := core.GoalBackoffWakeCronLabel
	marker := core.GoalBackoffWakeMarkerText
	id, ok := e.armOneShotWakeJob(wakeAtMS, "goal_backoff_wake", label, marker)
	if !ok {
		return "", false
	}
	e.goalBackoffWakeMu.Lock()
	e.goalBackoffWakeJobID = &id
	e.goalBackoffWakeMu.Unlock()
	return id, true
}

// CancelGoalBackoffWake cancels the tracked wake and recovers any durable active wake after rebuild.
func (e *AgentSessionEngine) CancelGoalBackoffWake() {
	e.goalBackoffWakeMu.Lock()
	e.goalBackoffWakeJobID = nil
	e.goalBackoffWakeMu.Unlock()
	if e.config.CronStore == nil || e.config.CronStore.Store == nil {
		return
	}
	binding, ok := e.kernelCronBinding()
	if !ok {
		return
	}
	jobs, err := e.config.CronStore.Store.List()
	if err != nil {
		log.Printf("failed to list goal wake jobs: %v", err)
		return
	}
	for _, job := range jobs {
		if job.Status != core.JobStatusActive || job.Label == nil || *job.Label != core.GoalBackoffWakeCronLabel || job.SessionID != binding.sessionID {
			continue
		}
		if _, err := e.config.CronStore.Store.Cancel(job.ID, core.NowMillis()); err != nil {
			log.Printf("failed to cancel goal wake job: %v", err)
		}
	}
}

// goalSnapshot reads the fresh, creation-based goal age under the session engine's goal lock.
func goalSnapshot(handles *BuiltHandles, wait bool) (types.GoalState, bool) {
	if handles == nil || handles.AutonomousBoundary.Session == nil {
		return types.GoalState{}, false
	}
	if wait {
		return handles.AutonomousBoundary.Session.GoalState(), true
	}
	return handles.AutonomousBoundary.Session.TryGoalState()
}

// CurrentGoalState reads the current goal when the driver is not mid-mutation.
func (e *AgentSessionEngine) CurrentGoalState() *types.GoalState {
	handles := e.LiveHandles()
	if handles == nil || handles.Goal.Driver == nil {
		return nil
	}
	goal := handles.Goal.Driver.PublishedState()
	return &goal
}

// ReleaseGoalWorkContinuation releases only the pending handle captured by the queued work.
func (e *AgentSessionEngine) ReleaseGoalWorkContinuation(work GoalTurnEndWork) {
	if work.PendingHandle != nil {
		work.PendingHandle.Store(false)
	}
}

// ReleaseGoalContinuationHandle releases an item-owned guard; nil deliberately does nothing.
func ReleaseGoalContinuationHandle(handle *atomic.Bool) {
	if handle != nil {
		handle.Store(false)
	}
}

// GoalUpdateIfChanged emits a changed goal state; wait controls lock contention behavior.
func (e *AgentSessionEngine) GoalUpdateIfChanged(emit func(EngineEvent) bool, wait bool) bool {
	h := e.LiveHandles()
	if h == nil {
		return true
	}
	goal, ok := goalSnapshot(h, wait)
	if !ok {
		return true
	}
	h.PublishedGoalMu.Lock()
	last := h.PublishedGoal
	if last != nil && reflect.DeepEqual(core.GoalUpdateDedupeProjection(*last), core.GoalUpdateDedupeProjection(goal)) {
		h.PublishedGoalMu.Unlock()
		return true
	}
	baselineOnly := last == nil && goal.Status == types.GoalStatusIdle
	replaced := last != nil && last.GoalID != nil && goal.GoalID != nil && *last.GoalID != *goal.GoalID
	copy := goal
	h.PublishedGoal = &copy
	h.PublishedGoalMu.Unlock()
	if baselineOnly {
		return true
	}
	if goal.Status != types.GoalStatusActive || replaced {
		e.CancelGoalBackoffWake()
	}
	payload, err := json.Marshal(map[string]any{"goal": goal})
	if err != nil {
		return false
	}
	return emit(EngineEvent{Type: "goal_update", Payload: payload})
}

// GoalTrackingEmit checks for state changes after each forwarded event.
func (e *AgentSessionEngine) GoalTrackingEmit(emit func(EngineEvent) bool) func(EngineEvent) bool {
	return func(event EngineEvent) bool {
		terminal := event.Type == "done" || event.Type == "done_aborted"
		if !emit(event) {
			return false
		}
		return e.GoalUpdateIfChanged(emit, terminal)
	}
}

func goalUpdateForHandles(handles *BuiltHandles) json.RawMessage {
	if handles == nil || handles.AutonomousBoundary.Session == nil {
		return nil
	}
	goal := handles.AutonomousBoundary.Session.GoalState()
	return handles.publishGoal(&goal)
}

func (e *AgentSessionEngine) mintGoalContinuation(ctx context.Context, trigger core.ContinuationTrigger, blockers core.GoalContinuationBlockers) (*GoalContinuation, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	handles := e.LiveHandles()
	if handles == nil || handles.AutonomousBoundary.Session == nil {
		return nil, nil
	}
	decision := handles.AutonomousBoundary.Session.ConsultGoalContinuation(trigger, blockers)
	if decision.Err != nil {
		return nil, decision.Err
	}
	if decision.Message == nil {
		if decision.BackoffWakeAt != nil {
			if _, ok := e.ScheduleGoalBackoffWake(*decision.BackoffWakeAt); !ok {
				log.Printf("beehive: could not schedule goal backoff wake")
			}
		}
		return nil, nil
	}
	e.CancelGoalBackoffWake()
	if late := e.refreshGoalContinuationWork(); late.InputQueued || (trigger == core.ContinuationTriggerOwedRetry && e.SessionIsClosed()) {
		if err := handles.AutonomousBoundary.Session.RollbackGoalContinuation(decision); err != nil {
			log.Printf("beehive: goal mint rollback persist failed: %v", err)
		}
		return nil, nil
	}
	customMessage, err := json.Marshal(decision.Message)
	if err != nil {
		handles.AutonomousBoundary.Session.ClearPendingGoalContinuation()
		return nil, err
	}
	return &GoalContinuation{
		Request:       PromptRequest{Source: "user", CustomMessage: customMessage},
		GoalUpdate:    goalUpdateForHandles(handles),
		PendingHandle: handles.PendingGoalContinuation,
		Rollback:      func() error { return handles.AutonomousBoundary.Session.RollbackGoalContinuation(decision) },
		DeferRollback: func() { handles.AutonomousBoundary.Session.DeferGoalContinuationRollback(decision) },
	}, nil
}

func (e *AgentSessionEngine) admitGoalContinuation(ctx context.Context, trigger core.ContinuationTrigger, blockers core.GoalContinuationBlockers) (bool, error) {
	return e.admitGoalContinuationWith(ctx, trigger, blockers, e.captureGoalAdmission())
}

func (e *AgentSessionEngine) admitGoalContinuationWith(ctx context.Context, trigger core.ContinuationTrigger, blockers core.GoalContinuationBlockers, admission *goalAdmissionSnapshot) (bool, error) {
	if admission.valid != nil {
		if err := admission.valid(); err != nil {
			return false, err
		}
	}
	if e.goalContinuation == nil || admission.admit == nil {
		return false, nil
	}
	continuation, err := e.mintGoalContinuation(ctx, trigger, blockers)
	if err != nil || continuation == nil {
		return false, err
	}
	if trigger == core.ContinuationTriggerOwedRetry && e.SessionIsClosed() {
		ReleaseGoalContinuationHandle(continuation.PendingHandle)
		return false, nil
	}
	work := GoalTurnEndWork{Request: continuation.Request, PendingHandle: continuation.PendingHandle, Rollback: continuation.Rollback, DeferRollback: continuation.DeferRollback}
	if len(continuation.GoalUpdate) > 0 {
		update := continuation.GoalUpdate
		work.GoalUpdate = &update
	}
	_, err = e.goalContinuation.deliver(work, admission.admit)
	if err != nil {
		return false, err
	}
	return true, nil
}

func (e *AgentSessionEngine) retryOwedGoalContinuationWith(blockers core.GoalContinuationBlockers, admission *goalAdmissionSnapshot) bool {
	minted, err := e.admitGoalContinuationWith(context.Background(), core.ContinuationTriggerOwedRetry, blockers, admission)
	if err != nil {
		log.Printf("beehive: failed to mint owed goal continuation: %v", err)
	}
	return minted
}

func (e *AgentSessionEngine) installGoalContinuationHooks() {
	e.SetGoalContinuationHooks(
		func(ctx context.Context) (*GoalContinuation, error) {
			if ctx != nil {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			blockers := e.refreshGoalContinuationWork()
			return e.mintGoalContinuation(ctx, core.ContinuationTriggerTurnEnd, blockers)
		},
		func() {
			if handles := e.BuiltHandles(); handles != nil && handles.AutonomousBoundary.Session != nil {
				handles.AutonomousBoundary.Session.ClearPendingGoalContinuation()
			}
		},
		func() *atomic.Bool {
			if handles := e.BuiltHandles(); handles != nil {
				return handles.PendingGoalContinuation
			}
			return nil
		},
		ReleaseGoalContinuationHandle,
	)
}

// GoalUpdatePublisher remains a small reusable dedupe seam for event tests.
type GoalStateSnapshot struct {
	GoalID     string          `json:"goalId"`
	Status     string          `json:"status"`
	Projection string          `json:"-"`
	Payload    json.RawMessage `json:"-"`
}
type GoalEventSink func(json.RawMessage) bool
type GoalUpdatePublisher struct {
	mu   sync.Mutex
	last *GoalStateSnapshot
}

func (p *GoalUpdatePublisher) Publish(state GoalStateSnapshot, emit GoalEventSink) bool {
	p.mu.Lock()
	if p.last != nil && p.last.GoalID == state.GoalID && p.last.Status == state.Status && p.last.Projection == state.Projection {
		p.mu.Unlock()
		return true
	}
	initialIdle := p.last == nil && state.Status == "idle"
	copy := state
	p.last = &copy
	p.mu.Unlock()
	return initialIdle || emit(state.Payload)
}

// PendingContinuation is a per-mint guard; stale queued work clears only its own handle.
type PendingContinuation struct{ pending atomic.Bool }

func (p *PendingContinuation) Arm() bool     { return p.pending.CompareAndSwap(false, true) }
func (p *PendingContinuation) Release()      { p.pending.Store(false) }
func (p *PendingContinuation) Pending() bool { return p.pending.Load() }
