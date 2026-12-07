package core

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

const maxCronTimeoutMs uint64 = 2_147_483_647
const failureBackoffBaseMs uint64 = 120_000
const failureBackoffCapMs uint64 = 3_600_000

// FailureBackoffMs returns the capped exponential delay for a consecutive failure streak.
func FailureBackoffMs(consecutiveFailures uint32) uint64 {
	if consecutiveFailures <= 1 {
		return failureBackoffBaseMs
	}
	shift := consecutiveFailures - 1
	if shift >= 5 {
		return failureBackoffCapMs
	}
	delay := failureBackoffBaseMs << shift
	if delay > failureBackoffCapMs {
		return failureBackoffCapMs
	}
	return delay
}

// AgentCronSchedulerHooks supplies job execution and optional lifecycle observations.
type AgentCronSchedulerHooks interface {
	RunJob(context.Context, *AgentCronJob) (*string, error)
}
type agentCronDispatchObserver interface {
	BeginDispatch(*AgentCronDispatch) func()
}
type agentCronClock interface{ Now() uint64 }
type agentCronErrorObserver interface{ OnError(*AgentCronJob, string) }

type AgentCronScheduler struct {
	core      *SchedulerCore
	timerMu   sync.Mutex
	cancel    context.CancelFunc
	timerDone chan struct{}
}
type SchedulerCore struct {
	store          *AgentCronJobStore
	hooks          AgentCronSchedulerHooks
	running        atomic.Bool
	stopped        atomic.Bool
	hasStarted     atomic.Bool
	lanesMu        sync.Mutex
	dispatchLanes  map[string]*cronDispatchLane
	streakMu       sync.Mutex
	failureStreaks map[string]uint32
	wake           chan struct{}
}
type cronDispatchLane struct {
	gate  chan struct{}
	users int
}
type pendingCronDispatch struct {
	dispatch AgentCronDispatch
	end      func()
}

func NewAgentCronScheduler(store *AgentCronJobStore, hooks AgentCronSchedulerHooks) *AgentCronScheduler {
	core := &SchedulerCore{store: store, hooks: hooks, dispatchLanes: map[string]*cronDispatchLane{}, failureStreaks: map[string]uint32{}, wake: make(chan struct{}, 1)}
	core.stopped.Store(true)
	return &AgentCronScheduler{core: core}
}
func (s *AgentCronScheduler) Start() {
	s.core.stopped.Store(false)
	if !s.core.hasStarted.Swap(true) {
		if _, err := s.core.store.RecoverInterruptedDispatches(s.core.now()); err != nil {
			slog.Warn("cron recovery failed at start", "error", err)
		}
	}
	s.scheduleNext()
}
func (s *AgentCronScheduler) Stop() {
	s.core.stopped.Store(true)
	s.timerMu.Lock()
	cancel := s.cancel
	s.cancel = nil
	s.timerDone = nil
	s.timerMu.Unlock()
	if cancel != nil {
		// A hook may ignore cancellation; stopping the timer must not wait for it.
		cancel()
	}
}
func (s *AgentCronScheduler) Wake() {
	if s.core.stopped.Load() {
		return
	}
	select {
	case s.core.wake <- struct{}{}:
	default:
	}
	s.scheduleNext()
}
func (s *AgentCronScheduler) RunDue(ctx context.Context) (int, error) {
	return s.core.runDueAt(ctx, s.core.now())
}
func (s *AgentCronScheduler) scheduleNext() {
	s.timerMu.Lock()
	defer s.timerMu.Unlock()
	if s.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.cancel = cancel
	s.timerDone = done
	go func() { defer close(done); s.core.timerLoop(ctx) }()
}
func (c *SchedulerCore) now() uint64 {
	if clock, ok := c.hooks.(agentCronClock); ok {
		return clock.Now()
	}
	return NowMillis()
}
func (c *SchedulerCore) runDueAt(ctx context.Context, now uint64) (int, error) {
	if c.stopped.Load() && c.hasStarted.Load() || !c.running.CompareAndSwap(false, true) {
		return 0, nil
	}
	defer c.running.Store(false)
	if _, err := c.store.RecoverInterruptedDispatches(now); err != nil {
		return 0, err
	}
	dispatches, err := c.store.ClaimDue(now, c.now())
	if err != nil {
		return 0, err
	}
	pending := make([]pendingCronDispatch, 0, len(dispatches))
	for i := range dispatches {
		var end func()
		if observer, ok := c.hooks.(agentCronDispatchObserver); ok {
			end = observer.BeginDispatch(&dispatches[i])
		}
		pending = append(pending, pendingCronDispatch{dispatch: dispatches[i], end: end})
	}
	var wg sync.WaitGroup
	var count atomic.Int64
	var failureMu sync.Mutex
	var failure error
	groups := make(map[string][]pendingCronDispatch)
	for _, entry := range pending {
		key := entry.dispatch.Job.ActiveSessionID
		groups[key] = append(groups[key], entry)
	}
	for _, entries := range groups {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, entry := range entries {
				result, err := c.dispatchSafely(ctx, entry)
				if err != nil {
					failureMu.Lock()
					if failure == nil {
						failure = err
					}
					failureMu.Unlock()
					continue
				}
				if result == nil || *result != "skipped" {
					count.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	return int(count.Load()), failure
}
func (c *SchedulerCore) dispatchSafely(ctx context.Context, entry pendingCronDispatch) (result *string, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("cron dispatch panicked: %v", recovered)
		}
	}()
	result = c.queueDispatch(ctx, entry)
	return result, nil
}
func (c *SchedulerCore) queueDispatch(ctx context.Context, entry pendingCronDispatch) *string {
	key := entry.dispatch.Job.ActiveSessionID
	c.lanesMu.Lock()
	lane := c.dispatchLanes[key]
	if lane == nil {
		lane = &cronDispatchLane{gate: make(chan struct{}, 1)}
		c.dispatchLanes[key] = lane
	}
	lane.users++
	c.lanesMu.Unlock()
	defer func() {
		c.lanesMu.Lock()
		lane.users--
		if lane.users == 0 && c.dispatchLanes[key] == lane {
			delete(c.dispatchLanes, key)
		}
		c.lanesMu.Unlock()
	}()
	lane.gate <- struct{}{}
	defer func() { <-lane.gate }()
	return c.runDispatch(ctx, entry)
}
func (c *SchedulerCore) runDispatch(ctx context.Context, entry pendingCronDispatch) *string {
	if entry.end != nil {
		defer entry.end()
	}
	dispatch := entry.dispatch
	job, found := c.store.GetClaimedJob(dispatch.Job.ID)
	if !found {
		if _, err := c.store.RecordDispatchResult(dispatch.ID, DispatchResultOptions{Now: ptrUint64(c.now()), Outcome: "skipped"}); err != nil {
			slog.Warn("cron dispatch result not saved", "error", err)
		}
		skipped := "skipped"
		return &skipped
	}
	runResult, runErr := c.hooks.RunJob(ctx, &job)
	var errText *string
	if runErr != nil {
		runResult = nil
		message := runErr.Error()
		errText = &message
		if observer, ok := c.hooks.(agentCronErrorObserver); ok {
			observer.OnError(&job, message)
		}
	}
	outcome := "ran"
	if runErr == nil && runResult != nil && *runResult == "skipped" {
		outcome = "skipped"
	}
	if _, err := c.store.RecordDispatchResult(dispatch.ID, DispatchResultOptions{Now: ptrUint64(c.now()), Outcome: outcome, Error: errText}); err != nil {
		slog.Warn("cron dispatch result not saved", "error", err)
	}
	if runErr != nil {
		now := c.now()
		streak := c.noteRunFailure(dispatch.Job.ID)
		until := saturatingAdd(now, FailureBackoffMs(streak))
		if _, err := c.store.DeferNextRun(dispatch.Job.ID, until); err != nil {
			slog.Warn("cron failure backoff not saved", "error", err)
		}
	} else if outcome == "ran" {
		c.clearRunFailure(dispatch.Job.ID)
	}
	return runResult
}
func (c *SchedulerCore) noteRunFailure(id string) uint32 {
	c.streakMu.Lock()
	defer c.streakMu.Unlock()
	n := c.failureStreaks[id]
	if n < ^uint32(0) {
		n++
	}
	c.failureStreaks[id] = n
	return n
}
func (c *SchedulerCore) clearRunFailure(id string) {
	c.streakMu.Lock()
	delete(c.failureStreaks, id)
	c.streakMu.Unlock()
}
func (c *SchedulerCore) timerLoop(ctx context.Context) {
	for {
		if c.stopped.Load() {
			return
		}
		next, err := c.store.NextActiveRunAt()
		if err != nil {
			slog.Warn("cron next-run lookup failed", "error", err)
		}
		if next == nil {
			select {
			case <-ctx.Done():
				return
			case <-c.wake:
				continue
			}
		}
		delay := uint64(1)
		if next != nil {
			now := c.now()
			if *next > now {
				delay = *next - now
			}
			if delay > maxCronTimeoutMs {
				delay = maxCronTimeoutMs
			}
		}
		timer := time.NewTimer(time.Duration(delay) * time.Millisecond)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return
		case <-c.wake:
			if !timer.Stop() {
				<-timer.C
			}
			continue
		case <-timer.C:
		}
		if c.stopped.Load() {
			return
		}
		if _, err := c.runDueAt(ctx, c.now()); err != nil {
			slog.Warn("cron scheduler dispatch pass failed", "error", err)
		}
	}
}
func ptrUint64(v uint64) *uint64 { return &v }
