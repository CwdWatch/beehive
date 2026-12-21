package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

const turnCheckpointRetryDelay = 250 * time.Millisecond

func waitTurnCheckpointRetry(ctx context.Context) bool {
	timer := time.NewTimer(turnCheckpointRetryDelay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

type TurnExecution func(context.Context, Lane, []QueuedItem) TurnSettle

// promptRequest converts one admitted queue batch into the engine wire request.
// The first item anchors the request; later items remain co-delivered rows.
func promptRequest(first QueuedItem, batched []QueuedItem, lane Lane) PromptRequest {
	rows := make([]PromptBatchRow, 0, len(batched))
	for _, item := range batched {
		images := make([]json.RawMessage, 0, len(item.Images))
		for _, image := range item.Images {
			if encoded, err := json.Marshal(image); err == nil {
				images = append(images, encoded)
			}
		}
		rows = append(rows, PromptBatchRow{Text: item.Message, Images: images})
	}
	images := make([]json.RawMessage, 0, len(first.Images))
	for _, image := range first.Images {
		if encoded, err := json.Marshal(image); err == nil {
			images = append(images, encoded)
		}
	}
	behavior := "steer"
	if lane == LaneFollowUp {
		behavior = "follow_up"
	}
	return PromptRequest{Message: first.Message, Source: "user", Images: images, CustomMessage: first.CustomMessage, Batch: rows, StreamingBehavior: &behavior, SkipPromptTemplates: first.SkipPromptTemplates}
}

// TurnRunner executes admitted queue batches serially and settles every item's waiter.
type TurnRunner struct {
	Worker  *Worker
	loop    *sessionLoop
	Work    <-chan struct{}
	Paused  func() bool
	Execute TurnExecution
	// BeforeExecute and AfterExecute expose the same admission/settle boundaries
	// used by the worker to publish action state and roster updates.
	BeforeExecute func(Lane, []QueuedItem) error
	AfterExecute  func(Lane, []QueuedItem, TurnSettle, bool) error
}

func (r *TurnRunner) withCore(fn func(*SessionCore)) error {
	if r.loop == nil {
		return errors.New("turn runner requires a session loop")
	}
	return r.loop.Do(context.Background(), func(core *SessionCore) error { fn(core); return nil })
}

func (r *TurnRunner) attachHeldLowNotice(batch []QueuedItem) []QueuedItem {
	if r.Worker == nil || len(batch) == 0 {
		return batch
	}
	engine, ok := r.Worker.Engine.(*AgentSessionEngine)
	if !ok {
		return batch
	}
	r.Worker.recoveryMu.Lock()
	item := TakeHeldLowNotice(engine.Inbox(), batch[0].Policy, r.Worker.mailbox)
	r.Worker.recoveryMu.Unlock()
	if item == nil {
		return batch
	}
	items := append([]QueuedItem(nil), batch...)
	item.SkipPromptTemplates = batch[0].SkipPromptTemplates
	items = append(items, *item)
	if items[0].CustomMessage == nil {
		last := items[len(items)-1]
		copy(items[1:], items[:len(items)-1])
		items[0] = last
	}
	return items
}

type turnPassivationSnapshot struct {
	valid        bool
	attached     bool
	compacting   bool
	shutdown     bool
	queued       bool
	lastActivity uint64
	cwd          string
}

func (r *TurnRunner) passivationSnapshot() (turnPassivationSnapshot, error) {
	if r.Worker == nil {
		return turnPassivationSnapshot{}, nil
	}
	if r.loop == nil {
		return turnPassivationSnapshot{}, errors.New("worker turn runner requires a session loop")
	}
	var snapshot turnPassivationSnapshot
	err := r.withCore(func(state *SessionCore) {
		if state == nil {
			return
		}
		w := r.Worker
		snapshot = turnPassivationSnapshot{
			valid:        true,
			attached:     w.attachedCount.Load() == 0,
			compacting:   state.Compacting,
			shutdown:     state.ShutdownRequested,
			queued:       len(state.steeringItems()) > 0 || len(state.followUpItems()) > 0 || len(state.PendingNextTurn) > 0 || state.QueuedInputSuspended || w.inputPauses.Paused(),
			lastActivity: state.LastActivityMS,
			cwd:          state.CWD,
		}
	})
	return snapshot, err
}

func idlePassivationThresholdMS(minutes uint64) uint64 {
	const millisecondsPerMinute = uint64(60_000)
	if minutes > ^uint64(0)/millisecondsPerMinute {
		return ^uint64(0)
	}
	return minutes * millisecondsPerMinute
}

func (r *TurnRunner) idlePassivationWindow() (time.Duration, bool, error) {
	snapshot, err := r.passivationSnapshot()
	if err != nil || !snapshot.valid || snapshot.compacting || snapshot.shutdown || snapshot.queued {
		return 0, false, err
	}
	now := uint64(time.Now().UnixMilli())
	if err := r.withCore(func(core *SessionCore) {
		if core != nil {
			core.LastActivityMS = now
		}
	}); err != nil {
		return 0, false, err
	}
	snapshot.lastActivity = now
	if !snapshot.attached || r.Worker.userBash != nil && r.Worker.userBash.IsRunning() {
		return 0, false, nil
	}
	settings := core.CreateSettingsManager(snapshot.cwd, r.Worker.Config.AgentDir).GetIdleEviction()
	if settings.Kind == core.IdleEvictionKindOff {
		return 0, false, nil
	}
	threshold := idlePassivationThresholdMS(settings.Minutes)
	idleMS := uint64(0)
	if now > snapshot.lastActivity {
		idleMS = now - snapshot.lastActivity
	}
	remainingMS := uint64(0)
	if threshold > idleMS {
		remainingMS = threshold - idleMS
	}
	const maxDurationMS = uint64(1<<63-1) / uint64(time.Millisecond)
	if remainingMS > maxDurationMS {
		remainingMS = maxDurationMS
	}
	return time.Duration(remainingMS) * time.Millisecond, true, nil
}

func (r *TurnRunner) maybeRequestIdlePassivation() error {
	w := r.Worker
	snapshot, err := r.passivationSnapshot()
	if err != nil {
		return err
	}
	if !snapshot.valid || !snapshot.attached || snapshot.compacting || snapshot.shutdown || snapshot.queued || w == nil {
		return nil
	}
	if w.userBash != nil && w.userBash.IsRunning() {
		return nil
	}
	settings := core.CreateSettingsManager(snapshot.cwd, w.Config.AgentDir).GetIdleEviction()
	if settings.Kind == core.IdleEvictionKindOff {
		return nil
	}
	threshold := idlePassivationThresholdMS(settings.Minutes)
	now := uint64(time.Now().UnixMilli())
	idleMS := uint64(0)
	if now > snapshot.lastActivity {
		idleMS = now - snapshot.lastActivity
	}
	if idleMS < threshold {
		return nil
	}
	engine, ok := w.Engine.(*AgentSessionEngine)
	if !ok || !engine.CanPassivateWorker() {
		return nil
	}
	snapshot, err = r.passivationSnapshot()
	if err != nil {
		return err
	}
	if !snapshot.valid || !snapshot.attached || snapshot.compacting || snapshot.shutdown || snapshot.queued || w.userBash != nil && w.userBash.IsRunning() {
		return nil
	}
	if engine.link == nil {
		return nil
	}
	command := map[string]any{"type": "worker_idle_passivation", "workerToken": w.Config.Token, "idleMinutes": settings.Minutes}
	if _, err := engine.link.RequestSuccess(command, 30*time.Second); err != nil {
		log.Printf("idle passivation request failed: %v", err)
	}
	return nil
}

func (r *TurnRunner) countIgnoredWake() error {
	if r.Worker == nil {
		return nil
	}
	engine, ok := r.Worker.Engine.(*AgentSessionEngine)
	if !ok {
		return nil
	}
	unread := 0
	if inbox := engine.Inbox(); inbox != nil {
		unread, _, _ = inbox.Count()
	}
	var paused bool
	if err := r.withCore(func(core *SessionCore) {
		if core != nil {
			paused = core.SettleBackgroundWake(unread)
		}
	}); err != nil {
		return err
	}
	if paused {
		r.Worker.PushRosterDelta()
	}
	return nil
}

func (r *TurnRunner) settleIdle(lane Lane, items []QueuedItem, settle TurnSettle) (bool, error) {
	var moreQueued bool
	err := r.withCore(func(core *SessionCore) {
		if core == nil {
			return
		}
		if core.ShutdownRequested && !core.TurnCancelled {
			var laneItems []QueuedItem
			switch lane {
			case LaneSteering:
				laneItems = core.steeringItems()
			case LaneFollowUp:
				laneItems = core.followUpItems()
			default:
				return
			}
			accepted := settle.acceptedRows
			if accepted < 0 {
				accepted = 0
			}
			if accepted > len(items) {
				accepted = len(items)
			}
			restored := make([]QueuedItem, 0, len(items)-accepted)
			for _, item := range items[accepted:] {
				if item.QueueKey == nil || *item.QueueKey != InboxLowPiggybackQueueKey {
					restored = append(restored, item)
				}
			}
			core.setQueue(lane, append(restored, laneItems...))
		}
		moreQueued = len(core.steeringItems()) > 0 || len(core.followUpItems()) > 0
		if !moreQueued && r.Worker != nil {
			if engine, ok := r.Worker.Engine.(interface{ ClearProgressNote() }); ok {
				engine.ClearProgressNote()
			}
		}
		if err := core.SettleCompactionClock(); err != nil {
			log.Printf("compaction clock checkpoint failed: %v", err)
		}
		core.Busy = false
		core.ActiveAction = nil
		clear(core.RunningAdmissionIDs)
		if r.Worker != nil {
			r.Worker.rosterPushes.Push()
		}
	})
	return moreQueued, err
}

func (r *TurnRunner) spawnCompactAutoRefine(ctx context.Context, engine *AgentSessionEngine, origin *RefinementOrigin) {
	worker := r.Worker
	if worker == nil || engine == nil || origin == nil {
		return
	}
	go func() {
		result, err := engine.consumeCompactAutoRefineRound(ctx)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("auto-refinement after compaction failed: %v", err)
				worker.emitRefinementEventForGeneration(origin, map[string]any{"type": "refine_failed", "error": err.Error()})
			}
			return
		}
		if result == nil {
			return
		}
		worker.emitRefinementRowForGeneration(origin, refinementOutcomeRow(*result))
		for _, edit := range result.AppliedEdits {
			if edit.Applied {
				worker.emitRefinementRowForGeneration(origin, refinementNoticeRow(*result))
				break
			}
		}
		worker.emitRefinementEventForGeneration(origin, map[string]any{"type": "refine_complete", "result": *result})
	}()
}

// nextDeliveryLane prefers steering, but a follow-up that has already been passed over once runs
// next: a busy session receives steering (notices, bash completions) at every turn boundary, and
// follow-ups queued behind them were otherwise never delivered.
func nextDeliveryLane(core *SessionCore) Lane {
	lane := LaneSteering
	if len(core.steeringItems()) == 0 || len(core.followUpItems()) != 0 && core.FollowUpPassedOver > 0 {
		lane = LaneFollowUp
	}
	if lane == LaneSteering && len(core.followUpItems()) != 0 {
		core.FollowUpPassedOver++
	} else if lane == LaneFollowUp {
		core.FollowUpPassedOver = 0
	}
	return lane
}

// Run processes queued turns until cancellation or a session-loop error.
func (r *TurnRunner) Run(ctx context.Context) error {
	if r.loop == nil {
		return errors.New("turn runner requires a session loop")
	}
	for {
		window, armed, err := r.idlePassivationWindow()
		if err != nil {
			return err
		}
		if armed {
			timer := time.NewTimer(window)
			select {
			case <-ctx.Done():
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				return nil
			case _, ok := <-r.Work:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				if !ok {
					return nil
				}
			case <-timer.C:
				if err := r.maybeRequestIdlePassivation(); err != nil {
					return err
				}
				continue
			}
		} else {
			select {
			case <-ctx.Done():
				return nil
			case _, ok := <-r.Work:
				if !ok {
					return nil
				}
			}
		}
		for {
			var lane Lane
			var batch []QueuedItem
			var parked []parkedTurnRow
			var backgroundOnly, runnable bool
			err := r.withCore(func(core *SessionCore) {
				if core == nil || core.ShutdownRequested {
					return
				}
				if core.QueuedInputSuspended || core.Compacting || core.HoldsBackgroundWakes() || (r.Paused != nil && r.Paused()) {
					core.Busy = false
					return
				}
				lane = nextDeliveryLane(core)
				batch = gatherDeliveryBatch(core, lane)
				if len(batch) == 0 {
					core.Busy = false
					return
				}
				parked = append([]parkedTurnRow(nil), core.PendingNextTurn...)
				backgroundOnly = true
				for _, item := range batch {
					if item.Priority != PriorityBackground {
						backgroundOnly = false
						break
					}
				}
				if !backgroundOnly {
					core.IgnoredBackgroundWakes = 0
				}
				core.Busy = true
				core.InboxReadSincePickup = false
				core.ReminderWake = batch[0].QueueKey != nil && *batch[0].QueueKey == InboxReminderQueueKey
				core.ToolUsesAtPickup = core.ToolUseCount
				core.StartCompactionClock()
				core.AbortRequested = false
				core.RetryAbortRequested = false
				core.TurnCancelled = false
				clear(core.RunningToolCalls)
				clear(core.RunningAdmissionIDs)
				for _, item := range batch {
					if item.AdmissionID != nil {
						core.RunningAdmissionIDs[*item.AdmissionID] = struct{}{}
					}
				}
				runnable = true
			})
			if err != nil {
				return err
			}
			if !runnable {
				break
			}
			batch = r.attachHeldLowNotice(batch)
			if len(batch) == 1 && len(batch[0].CustomMessage) == 0 {
				command := parsePromptSessionCommand(batch[0].Message)
				if command != nil && (command.Name == "refine" || command.Name == "autonomous" || command.Name == "compact") {
					parked = nil
				}
			}
			batch[0].parkedRows = parked
			var autoRefineEngine *AgentSessionEngine
			var reviewOrigin *RefinementOrigin
			if r.Worker != nil {
				autoRefineEngine, _ = r.Worker.Engine.(*AgentSessionEngine)
				reviewOrigin = r.Worker.refinementOrigin()
			}
			if r.BeforeExecute != nil {
				if err := r.BeforeExecute(lane, batch); err != nil {
					var restored []QueuedItem
					for _, item := range batch {
						if item.QueueKey != nil && *item.QueueKey == InboxLowPiggybackQueueKey {
							continue
						}
						restored = append(restored, item)
					}
					if restoreErr := r.withCore(func(core *SessionCore) {
						var remaining []QueuedItem
						if lane == LaneFollowUp {
							remaining = core.followUpItems()
						} else {
							remaining = core.steeringItems()
						}
						core.setQueue(lane, append(restored, remaining...))
						core.Busy = false
						core.ActiveAction = nil
						clear(core.RunningAdmissionIDs)
					}); restoreErr != nil {
						return errors.Join(err, restoreErr)
					}
					log.Printf("turn start checkpoint failed; retrying: %v", err)
					if !waitTurnCheckpointRetry(ctx) {
						return nil
					}
					continue
				}
			}
			settle := TurnSettle{Kind: TurnFailed, Text: "turn executor is unavailable"}
			if r.Execute != nil {
				settle = r.Execute(ctx, lane, batch)
			}
			moreQueued, err := r.settleIdle(lane, batch, settle)
			if err != nil {
				return err
			}
			if settle.Kind == TurnCompleted && autoRefineEngine != nil {
				autoRefineEngine.noteSettledTurnSinceAutoRefineReview()
			}
			if r.AfterExecute != nil {
				for {
					err := r.AfterExecute(lane, batch, settle, moreQueued)
					if err == nil {
						break
					}
					log.Printf("turn end checkpoint failed; retrying: %v", err)
					if !waitTurnCheckpointRetry(ctx) {
						return nil
					}
				}
			}
			if backgroundOnly {
				if err := r.countIgnoredWake(); err != nil {
					return err
				}
			}
			if r.Worker != nil {
				if engine, ok := r.Worker.Engine.(*AgentSessionEngine); ok && engine.CanPassivateWorker() {
					if err := engine.ReleaseSettledChildKernel(ctx); err != nil {
						log.Printf("unable to release settled child kernel: %v", err)
					}
				}
			}
			for _, item := range batch {
				if item.Done != nil {
					item.Done <- settle
					close(item.Done)
				}
			}
			if autoRefineEngine != nil && reviewOrigin != nil {
				r.spawnCompactAutoRefine(ctx, autoRefineEngine, reviewOrigin)
			}
			if !moreQueued {
				break
			}
		}
	}
}
