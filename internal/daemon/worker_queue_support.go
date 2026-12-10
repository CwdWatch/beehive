package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/csmoke66/beehive/internal/types"

	"github.com/csmoke66/beehive/internal/core"
)

// QueueCheckpoint describes a lifecycle update after a queue mutation.
type QueueCheckpoint struct {
	Admitted  bool
	Operation string
}

func (w *Worker) checkpointTurnBoundary(turn *WorkerTurnInFlight, operation string) error {
	if w == nil || w.Core == nil {
		return nil
	}
	w.recoveryMu.Lock()
	defer w.recoveryMu.Unlock()
	if !w.recoveryJournalReady {
		return nil
	}
	journal, err := w.recoveryJournalLocked()
	if err != nil {
		return err
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	return loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return nil
		}
		sessionID := ""
		var sessionFile *string
		if session.Store != nil {
			sessionID = session.Store.Header.ID
			path := session.Store.Path
			sessionFile = &path
		}
		busy := session.Busy || len(session.steeringItems()) != 0 || len(session.followUpItems()) != 0
		return journal.RecordTurn(session.ActiveSessionID, sessionID, sessionFile, turn, busy, operation)
	})
}

// checkpointQueueRecovery records suspension and the busy verdict in the session loop.
func (w *Worker) checkpointQueueRecovery(checkpoint QueueCheckpoint) error {
	w.recoveryMu.Lock()
	defer w.recoveryMu.Unlock()
	journal := w.recoveryJournal
	if journal == nil {
		return nil
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	return loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return nil
		}
		busy := checkpoint.Admitted || session.Busy || len(session.steeringItems()) != 0 || len(session.followUpItems()) != 0
		sessionID := ""
		var sessionFile *string
		if session.Store != nil {
			sessionID = session.Store.Header.ID
			path := session.Store.Path
			sessionFile = &path
		}
		return journal.RecordQueueState(session.ActiveSessionID, sessionID, sessionFile, busy, checkpoint.Operation, session.QueuedInputSuspended)
	})
}

// clearWithdrawnProgressNoteLocked removes a note only after its reported queue is empty.
func (w *Worker) clearWithdrawnProgressNoteLocked() {
	if w.Core == nil || w.Core.Busy || len(w.Core.steeringItems()) != 0 || len(w.Core.followUpItems()) != 0 {
		return
	}
	if engine, ok := w.Engine.(*AgentSessionEngine); ok {
		engine.ClearProgressNote()
	}
}

// WithdrawDrainedInboxNotice reconciles arrival/reminder rows after a read hook.
func (w *Worker) WithdrawDrainedInboxNotice(engine *AgentSessionEngine, inbox *core.SessionInbox) bool {
	if w == nil || w.Core == nil || engine == nil || inbox == nil {
		return false
	}
	generation := w.replacementGeneration.Load()
	if err := w.lockEngineAdmission(generation); err != nil {
		return false
	}
	var journal *WorkerRecoveryJournal
	if w.recoveryJournalReady {
		journal, _ = w.recoveryJournalLocked()
	}
	loop, release := w.acquireSessionLoop()
	changed := false
	var checkpointErr error
	err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return nil
		}
		if err := w.checkEngineAdmissionGeneration(generation); err != nil {
			return err
		}
		if current, ok := w.Engine.(*AgentSessionEngine); ok && current != engine {
			return nil
		}
		engine.inboxMu.Lock()
		if engine.inbox != inbox {
			engine.inboxMu.Unlock()
			return nil
		}
		session.IgnoredBackgroundWakes = 0
		session.InboxReadSincePickup = true
		changed = refreshAgentInboxRowsLocked(engine, inbox, session)
		engine.inboxMu.Unlock()
		w.clearWithdrawnProgressNoteLocked()
		if changed && journal != nil {
			busy := session.Busy || len(session.steeringItems()) != 0 || len(session.followUpItems()) != 0
			checkpointErr = w.recordInboxQueue(journal, "queue_mutated", busy, session.steeringItems(), session.followUpItems())
		}
		if changed {
			close(w.stateChanged)
			w.stateChanged = make(chan struct{})
		}
		return nil
	})
	release()
	w.recoveryMu.Unlock()
	if err != nil {
		slogDaemonError("reconcile drained inbox", err)
		return false
	}
	if checkpointErr != nil {
		slogDaemonError("checkpoint drained inbox", checkpointErr)
	}
	if changed {
		w.notifyInboxWork()
	}
	return changed
}

// AdmitAutonomousFollowUp admits a held autonomous continuation behind the
// current turn and journals it before waking the serial runner.
func (w *Worker) AdmitAutonomousFollowUp(text string) error {
	if w == nil {
		return fmt.Errorf("worker is unavailable")
	}
	return w.admitAutonomousFollowUp(w.replacementGeneration.Load(), text, nil)
}

func (w *Worker) admitAutonomousFollowUp(generation uint64, text string, valid func() bool) error {
	if w == nil || w.Core == nil {
		return fmt.Errorf("worker is unavailable")
	}
	if err := w.lockEngineAdmission(generation); err != nil {
		return err
	}
	loop, release := w.acquireSessionLoop()
	var hasMailbox bool
	err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return fmt.Errorf("session core is unavailable")
		}
		if err := w.checkEngineAdmissionGeneration(generation); err != nil {
			return err
		}
		if valid != nil && !valid() {
			return errAutonomousEpochChanged
		}
		item := QueuedItem{Message: text, Priority: PriorityBackground, QueueKey: inboxStringPtr(AutonomousQueueKey), Policy: TurnInjected}
		if _, err := w.acceptQueueInputLocked(&item, LaneFollowUp); err != nil {
			return fmt.Errorf("persist autonomous continuation: %w", err)
		}
		session.setQueue(LaneFollowUp, append(session.followUpItems(), item))
		hasMailbox = w.mailbox != nil
		return nil
	})
	release()
	w.recoveryMu.Unlock()
	if err != nil {
		return err
	}
	if !hasMailbox {
		if err := w.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: "follow_up_queued"}); err != nil {
			return err
		}
	}
	w.notifyInboxWork()
	return nil
}

// AdmitKernelNotice routes detached completion rows through steering. Busy
// sessions expose the row; an idle session receives an injected turn.
func (w *Worker) AdmitKernelNotice(notice core.KernelNotice, engine *AgentSessionEngine) error {
	if w == nil {
		return fmt.Errorf("worker is unavailable")
	}
	return w.admitKernelNotice(w.replacementGeneration.Load(), notice, engine)
}

func (w *Worker) admitKernelNotice(generation uint64, notice core.KernelNotice, engine *AgentSessionEngine) error {
	if w == nil || w.Core == nil || engine != nil && engine.SessionIsClosed() {
		return nil
	}
	content := notice.Row.Content.Text
	custom, err := json.Marshal(map[string]any{"role": "custom", "customType": notice.Row.CustomType, "content": notice.Row.Content, "display": notice.Row.Display, "details": json.RawMessage(notice.Row.Details), "timestamp": notice.Row.Timestamp})
	if err != nil {
		return err
	}
	if err := w.lockEngineAdmission(generation); err != nil {
		return err
	}
	if engine != nil && engine.SessionIsClosed() {
		w.recoveryMu.Unlock()
		return nil
	}
	loop, release := w.acquireSessionLoop()
	var hasMailbox, admitted bool
	err = loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return fmt.Errorf("session core is unavailable")
		}
		if err := w.checkEngineAdmissionGeneration(generation); err != nil {
			return err
		}
		if engine != nil && engine.SessionIsClosed() {
			return nil
		}
		policy, visible := TurnInjected, false
		if session.Busy {
			policy, visible = TurnQueued, true
		}
		preview := notice.PreviewLabel + ": " + content
		item := QueuedItem{Message: content, Priority: PriorityBackground, Preview: &preview, CustomMessage: custom, QueueVisible: visible, Policy: policy}
		if _, err := w.acceptQueueInputLocked(&item, LaneSteering); err != nil {
			return fmt.Errorf("persist kernel notice: %w", err)
		}
		session.setQueue(LaneSteering, append(session.steeringItems(), item))
		hasMailbox, admitted = w.mailbox != nil, true
		return nil
	})
	release()
	w.recoveryMu.Unlock()
	if err != nil {
		return err
	}
	if !admitted {
		return nil
	}
	if !hasMailbox {
		if err := w.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: "steer_queued"}); err != nil {
			return err
		}
	}
	w.notifyInboxWork()
	return nil
}

// AdmitGoalFollowUp queues a goal continuation. Budget-limit work is steering;
// ordinary continuation work follows the current turn.
func (w *Worker) AdmitGoalFollowUp(work GoalTurnEndWork) error {
	if w == nil {
		return fmt.Errorf("worker is unavailable")
	}
	return w.admitGoalFollowUp(w.replacementGeneration.Load(), work)
}

func (w *Worker) admitGoalFollowUp(generation uint64, work GoalTurnEndWork) error {
	if w == nil || w.Core == nil {
		return fmt.Errorf("worker unavailable for goal continuation")
	}
	lane, operation := LaneFollowUp, "follow_up_queued"
	if work.BudgetLimit {
		lane, operation = LaneSteering, "steer_queued"
	}
	message := work.Request.Message
	if message == "" {
		message = work.Text
	}
	imagePayload, err := json.Marshal(map[string]any{"images": work.Request.Images})
	if err != nil {
		return err
	}
	item := QueuedItem{Message: message, Priority: PriorityBackground, CustomMessage: cloneRaw(work.Request.CustomMessage), Images: parsePromptImages(imagePayload), Policy: TurnInjected}
	if err := w.lockEngineAdmission(generation); err != nil {
		return err
	}
	loop, release := w.acquireSessionLoop()
	err = loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return fmt.Errorf("session core is unavailable")
		}
		if err := w.checkEngineAdmissionGeneration(generation); err != nil {
			return err
		}
		if _, err := w.acceptQueueInputLocked(&item, lane); err != nil {
			return fmt.Errorf("persist goal continuation: %w", err)
		}
		steering := append([]QueuedItem(nil), session.steeringItems()...)
		followUp := append([]QueuedItem(nil), session.followUpItems()...)
		if lane == LaneFollowUp {
			followUp = EnqueuePriority(followUp, item)
		} else {
			steering = EnqueuePriority(steering, item)
		}
		if journal := w.recoveryJournal; journal != nil && w.mailbox == nil {
			if err := w.recordInboxQueue(journal, operation, true, steering, followUp); err != nil {
				return fmt.Errorf("persist goal continuation: %w", err)
			}
		}
		session.setQueues(steering, followUp)
		if work.GoalUpdate != nil {
			session.PersistGoalState(json.RawMessage(*work.GoalUpdate))
		}
		return nil
	})
	release()
	w.recoveryMu.Unlock()
	if err != nil {
		return err
	}
	if work.GoalUpdate != nil {
		frame, marshalErr := json.Marshal(map[string]any{"type": "goal_update", "goal": json.RawMessage(*work.GoalUpdate)})
		if marshalErr != nil {
			slogDaemonError("encode goal update", marshalErr)
		} else {
			loop, release := w.acquireSessionLoop()
			emitErr := loop.Do(context.Background(), func(session *SessionCore) error {
				if session == nil || w.checkEngineAdmissionGeneration(generation) != nil {
					return nil
				}
				return w.enqueueSessionEventLocked(session, frame)
			})
			release()
			if emitErr != nil {
				slogDaemonError("enqueue goal update", emitErr)
			}
		}
	}
	w.notifyInboxWork()
	return nil
}

// flushFullInbox checkpoints the complete handoff before acknowledging inbox records.
func flushFullInbox(w *Worker, journal *WorkerRecoveryJournal, inbox *core.SessionInbox, lane Lane) bool {
	accepted := false
	if inbox == nil || journal == nil {
		return false
	}
	return inbox.DeliverFullMailbox(func(text string, messages []core.InboxMessage) bool {
		row, _ := json.Marshal(core.CreateInboxNoticeRow(text, types.InboxNoticeClassArrival, uint64(time.Now().UnixMilli())))
		item := QueuedItem{InputIDs: inboxReadMailboxIDs(w.mailbox, messages), Message: text, Priority: PriorityPinned, Preview: inboxStringPtr("Full inbox: all messages"), CustomMessage: row, QueueVisible: w.Core.Busy, Policy: TurnInjected}
		if w.Core.Busy {
			item.Policy = TurnQueued
		}
		steering := removeInboxRows(append([]QueuedItem(nil), w.Core.steeringItems()...), InboxArrivalQueueKey, InboxReminderQueueKey)
		follow := removeInboxRows(append([]QueuedItem(nil), w.Core.followUpItems()...), InboxArrivalQueueKey, InboxReminderQueueKey)
		operation := "steer_queued"
		if lane == LaneFollowUp {
			follow = EnqueuePriority(follow, item)
			operation = "follow_up_queued"
		} else {
			steering = EnqueuePriority(steering, item)
		}
		if w.recordInboxQueue(journal, operation, true, steering, follow) != nil {
			return false
		}
		w.Core.setQueues(steering, follow)
		accepted = true
		return true
	}) && accepted
}

func undeliveredInboxMessages(mailbox *core.Mailbox, messages []core.InboxMessage) []core.InboxMessage {
	if mailbox == nil {
		return messages
	}
	pending := make(map[string]bool)
	for _, input := range mailbox.Pending() {
		pending[input.ID] = true
	}
	filtered := make([]core.InboxMessage, 0, len(messages))
	for _, message := range messages {
		meta, _ := message.Meta.(map[string]any)
		id := message.MailboxID
		if id == "" && message.Class == core.InboxClassAgentMessage {
			id, _ = meta["id"].(string)
		}
		if id != "" && mailbox.Has(id) && (!pending[id] || mailbox.Notified(id)) {
			continue
		}
		filtered = append(filtered, message)
	}
	return filtered
}

func inboxMailboxIDs(mailbox *core.Mailbox, messages []core.InboxMessage) []string {
	if mailbox == nil {
		return nil
	}
	var ids []string
	for _, message := range messages {
		meta, _ := message.Meta.(map[string]any)
		id := message.MailboxID
		if id == "" && message.Class == core.InboxClassAgentMessage {
			id, _ = meta["id"].(string)
		}
		if id != "" && mailbox.Has(id) {
			ids = append(ids, id)
		}
	}
	return ids
}

func inboxReadMailboxIDs(mailbox *core.Mailbox, messages []core.InboxMessage) []string {
	return inboxMailboxIDs(mailbox, messages)
}

// flushHighInbox checkpoints and delivers only high-priority unread bodies.
// High priority uses steering at the next turn boundary, even when follow-up was requested.
func flushHighInbox(w *Worker, journal *WorkerRecoveryJournal, inbox *core.SessionInbox) bool {
	accepted := false
	if inbox == nil || journal == nil {
		return false
	}
	return inbox.DeliverHighMessages(func(text string, messages []core.InboxMessage) bool {
		row, _ := json.Marshal(core.CreateInboxNoticeRow(text, types.InboxNoticeClassArrival, uint64(time.Now().UnixMilli())))
		item := QueuedItem{InputIDs: inboxReadMailboxIDs(w.mailbox, messages), Message: text, Priority: PriorityPinned, Preview: inboxStringPtr("High-priority inbox message"), CustomMessage: row, QueueVisible: w.Core.Busy, Policy: TurnInjected}
		if w.Core.Busy {
			item.Policy = TurnQueued
		}
		steering := append([]QueuedItem{item}, w.Core.steeringItems()...)
		if w.recordInboxQueue(journal, "steer_queued", true, steering, w.Core.followUpItems()) != nil {
			return false
		}
		w.Core.setQueue(LaneSteering, steering)
		accepted = true
		return true
	}) && accepted
}

// AdmitInboxNotice stores the arrival and coalesces its visible wake row. A low
// priority arrival is retained silently; medium/high arrivals wake the runner.
func (w *Worker) AdmitInboxNotice(inbox *core.SessionInbox, engine *AgentSessionEngine, notice core.InboxNotice, lane Lane, closed func() bool) (bool, error) {
	return w.admitInboxNotice(engine, inbox, notice, lane, closed, false)
}

func (w *Worker) admitInboxNotice(engine *AgentSessionEngine, inbox *core.SessionInbox, notice core.InboxNotice, lane Lane, closed func() bool, withoutWake bool) (bool, error) {
	return w.admitInboxNoticeForGeneration(engine, inbox, notice, lane, closed, withoutWake, nil)
}

func (w *Worker) admitInboxNoticeForGeneration(engine *AgentSessionEngine, inbox *core.SessionInbox, notice core.InboxNotice, lane Lane, closed func() bool, withoutWake bool, generation *uint64) (bool, error) {
	if w == nil || w.Core == nil || inbox == nil || engine == nil {
		return false, fmt.Errorf("Target session is closed")
	}
	var waited bool
	var err error
	if generation != nil {
		err = w.lockEngineAdmission(*generation)
	} else {
		waited, err = w.lockAdmissionRecovery(context.Background())
	}
	if err != nil {
		return false, err
	}
	defer w.recoveryMu.Unlock()
	if waited {
		inbox = engine.Inbox()
		if inbox == nil {
			return false, fmt.Errorf("Target session is closed")
		}
	}
	var journal *WorkerRecoveryJournal
	if w.recoveryJournalReady {
		journal, _ = w.recoveryJournalLocked()
	}
	if closed != nil && closed() {
		return false, fmt.Errorf("Target session is closed")
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	var queued bool
	err = loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return fmt.Errorf("Target session is closed")
		}
		if generation != nil {
			if err := w.checkEngineAdmissionGeneration(*generation); err != nil {
				return err
			}
		}
		var innerErr error
		queued, innerErr = func() (bool, error) {
			if notice.Class == core.InboxClassAgentMessage && w.agentMessages.Paused() {
				return false, fmt.Errorf("Agent messaging is paused")
			}
			if !engine.IsLiveInbox(inbox) {
				return false, fmt.Errorf("Target session is closed")
			}
			priority := notice.Priority()
			engine.inboxMu.Lock()
			if engine.inbox != inbox {
				engine.inboxMu.Unlock()
				return false, fmt.Errorf("Target session is closed")
			}
			agentMessage := notice.Class == core.InboxClassAgentMessage
			if agentMessage {
				_, _, classes := inbox.Count()
				count := int(classes[core.InboxClassAgentMessage])
				if pendingAgentMessages(count, session.steeringItems(), session.followUpItems()) >= core.DefaultAgentMessageMaxPendingPerSession {
					engine.inboxMu.Unlock()
					if withoutWake || journal == nil || !flushFullInbox(w, journal, inbox, LaneSteering) {
						return false, core.AssertAgentMessageQueueCapacity(pendingAgentMessages(count, session.steeringItems(), session.followUpItems()), core.DefaultAgentMessageMaxPendingPerSession)
					}
					engine.inboxMu.Lock()
					if engine.inbox != inbox {
						engine.inboxMu.Unlock()
						return false, fmt.Errorf("Target session is closed")
					}
					engine.inboxArrivals = nil
					_, _, classes = inbox.Count()
					count = int(classes[core.InboxClassAgentMessage])
					if pendingAgentMessages(count, session.steeringItems(), session.followUpItems()) >= core.DefaultAgentMessageMaxPendingPerSession {
						engine.inboxMu.Unlock()
						return false, core.AssertAgentMessageQueueCapacity(pendingAgentMessages(count, session.steeringItems(), session.followUpItems()), core.DefaultAgentMessageMaxPendingPerSession)
					}
				}
			}
			_, duplicate, err := w.acceptInboxInputLocked(&notice, lane, withoutWake)
			if err != nil {
				engine.inboxMu.Unlock()
				return false, fmt.Errorf("Could not persist agent message: %w", err)
			}
			if duplicate {
				engine.inboxMu.Unlock()
				return session.Busy, nil
			}
			message := inbox.Push(notice, uint64(time.Now().UnixMilli()))
			if agentMessage && !withoutWake {
				session.QueuedInputSuspended = false
			}
			// A new arrival is new information: the ignored-wake pause only covers re-waking for notices
			// the session has already seen. Without this, a session that ended its turn to wait for a
			// bash completion never woke when it arrived.
			if !withoutWake && priority != core.InboxPriorityLow {
				session.IgnoredBackgroundWakes = 0
			}
			engine.inboxArrivals = append(engine.inboxArrivals, message)
			engine.inboxMu.Unlock()
			queued := session.Busy
			if agentMessage && journal != nil && !withoutWake {
				flushLane := lane
				if priority == core.InboxPriorityHigh {
					flushLane = LaneSteering
				}
				for _, queued := range session.steeringItems() {
					if queued.QueueKey != nil && *queued.QueueKey == InboxArrivalQueueKey {
						flushLane = LaneSteering
						break
					}
				}
				if flushFullInbox(w, journal, inbox, flushLane) {
					engine.setInboxArrivalBatch(inbox, nil)
					w.notifyInboxWork()
					return queued, nil
				}
				if priority == core.InboxPriorityHigh && flushHighInbox(w, journal, inbox) {
					refreshAgentInboxRows(engine, inbox, session)
					_ = w.recordInboxQueue(journal, "queue_mutated", true, session.steeringItems(), session.followUpItems())
					w.notifyInboxWork()
					return queued, nil
				}
			}
			batch, _ := engine.inboxArrivalBatch(inbox)
			batch = undeliveredInboxMessages(w.mailbox, batch)
			coalescing := false
			for _, item := range append(append([]QueuedItem{}, session.steeringItems()...), session.followUpItems()...) {
				if item.QueueKey != nil && *item.QueueKey == "inbox:arrival" {
					coalescing = true
					break
				}
			}
			if !coalescing && len(batch) > 1 && core.EffectiveInboxPriority(batch[:len(batch)-1]) != core.InboxPriorityLow {
				batch = []core.InboxMessage{message}
			}
			engine.setInboxArrivalBatch(inbox, batch)
			if priority == core.InboxPriorityLow && !coalescing {
				return queued, nil
			}
			unread, _, _ := inbox.Count()
			preview, text := core.ArrivalNotice(batch, unread)
			text = core.AppendInboxPriorityDetails(text, batch)
			custom, _ := json.Marshal(core.CreateInboxNoticeRow(text, types.InboxNoticeClassArrival, uint64(time.Now().UnixMilli())))
			policy, visible := TurnInjected, false
			if queued {
				policy, visible = TurnQueued, true
			}
			if coalescing {
				for _, item := range session.steeringItems() {
					if item.QueueKey != nil && *item.QueueKey == "inbox:arrival" {
						lane = LaneSteering
					}
				}
			}
			session.setQueue(LaneSteering, removeInboxRows(session.steeringItems(), "inbox:arrival"))
			session.setQueue(LaneFollowUp, removeInboxRows(session.followUpItems(), "inbox:arrival"))
			session.Enqueue(lane, QueuedItem{InputIDs: inboxMailboxIDs(w.mailbox, batch), Message: text, Priority: PriorityBackground, Preview: &preview, CustomMessage: custom, QueueKey: inboxStringPtr("inbox:arrival"), QueueVisible: visible, Policy: policy})
			if journal != nil {
				_ = w.recordInboxQueue(journal, "steer_queued", true, session.steeringItems(), session.followUpItems())
			}
			if priority != core.InboxPriorityLow {
				w.notifyInboxWork()
			}
			return queued, nil
		}()
		return innerErr
	})
	return queued, err
}

// AdmitClosedSessionInboxNotice durably appends to the still-live inbox without queuing a wake.
func (w *Worker) AdmitClosedSessionInboxNotice(inbox *core.SessionInbox, engine *AgentSessionEngine, notice core.InboxNotice) (bool, error) {
	if w == nil || w.Core == nil || inbox == nil || engine == nil {
		return false, fmt.Errorf("Target session is closed")
	}
	waited, err := w.lockAdmissionRecovery(context.Background())
	if err != nil {
		return false, err
	}
	if waited {
		inbox = engine.Inbox()
		if inbox == nil {
			w.recoveryMu.Unlock()
			return false, fmt.Errorf("Target session is closed")
		}
		if !engine.SessionIsClosed() {
			w.recoveryMu.Unlock()
			return w.admitInboxNotice(engine, inbox, notice, LaneFollowUp, engine.SessionIsClosed, true)
		}
	}
	defer w.recoveryMu.Unlock()
	loop, release := w.acquireSessionLoop()
	defer release()
	var queued bool
	err = loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return fmt.Errorf("Target session is closed")
		}
		var innerErr error
		queued, innerErr = func() (bool, error) {
			if notice.Class == core.InboxClassAgentMessage && w.agentMessages.Paused() {
				return false, fmt.Errorf("Agent messaging is paused")
			}
			engine.inboxMu.Lock()
			defer engine.inboxMu.Unlock()
			if engine.inbox != inbox || !engine.SessionIsClosed() {
				return false, fmt.Errorf("Target session is closed")
			}
			_, _, classes := inbox.Count()
			count := int(classes[core.InboxClassAgentMessage])
			if pendingAgentMessages(count, session.steeringItems(), session.followUpItems()) >= core.DefaultAgentMessageMaxPendingPerSession {
				return false, core.AssertAgentMessageQueueCapacity(pendingAgentMessages(count, session.steeringItems(), session.followUpItems()), core.DefaultAgentMessageMaxPendingPerSession)
			}
			queued := session.Busy
			_, duplicate, err := w.acceptInboxInputLocked(&notice, LaneFollowUp, true)
			if err != nil {
				return false, fmt.Errorf("Could not persist agent message: %w", err)
			}
			if duplicate {
				return queued, nil
			}
			inbox.Push(notice, uint64(time.Now().UnixMilli()))
			return queued, nil
		}()
		return innerErr
	})
	return queued, err
}

// AdmitInboxNoticeWithoutWake stores an advisory without creating a queue row or waking the runner.
func (w *Worker) AdmitInboxNoticeWithoutWake(inbox *core.SessionInbox, engine *AgentSessionEngine, notice core.InboxNotice, lane Lane, closed func() bool) (bool, error) {
	return w.admitInboxNotice(engine, inbox, notice, lane, closed, true)
}

// WithdrawBashCompletion retracts only the matching queued completion and its
// durable inbox record; pid alone is insufficient because processes are reused.
func (w *Worker) WithdrawBashCompletion(inbox *core.SessionInbox, engine *AgentSessionEngine, notice core.BashConsumedNotice) error {
	if w == nil {
		return nil
	}
	return w.withdrawBashCompletion(w.replacementGeneration.Load(), inbox, engine, notice)
}

func (w *Worker) withdrawBashCompletion(generation uint64, inbox *core.SessionInbox, engine *AgentSessionEngine, notice core.BashConsumedNotice) error {
	if w == nil || w.Core == nil {
		return nil
	}
	if err := w.lockEngineAdmission(generation); err != nil {
		return err
	}
	defer w.recoveryMu.Unlock()
	var journal *WorkerRecoveryJournal
	if w.recoveryJournalReady {
		journal, _ = w.recoveryJournalLocked()
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	return loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return nil
		}
		if err := w.checkEngineAdmissionGeneration(generation); err != nil {
			return err
		}
		if inbox != nil && engine != nil {
			engine.inboxMu.Lock()
			if engine.inbox != inbox {
				engine.inboxMu.Unlock()
				return nil
			}
		}
		matches := func(item QueuedItem) bool {
			var row struct {
				CustomType string `json:"customType"`
				Details    struct {
					PID     uint32 `json:"pid"`
					Command string `json:"command"`
				} `json:"details"`
			}
			return json.Unmarshal(item.CustomMessage, &row) == nil && row.CustomType == core.ASYNC_BASH_COMPLETION_CUSTOM_TYPE && row.Details.PID == notice.PID && row.Details.Command == notice.Command
		}
		var ids []string
		found := false
		for _, lane := range [][]QueuedItem{session.steeringItems(), session.followUpItems()} {
			for _, item := range lane {
				if matches(item) {
					found = true
					if item.InputID != "" {
						ids = append(ids, item.InputID)
					}
					break
				}
			}
			if found {
				break
			}
		}
		withdrawn := false
		withdraw := func() error {
			if w.mailbox != nil {
				if err := w.mailbox.WithdrawMany(ids); err != nil {
					return err
				}
			}
			withdrawn = true
			return nil
		}
		rowsChanged := false
		if inbox != nil && engine != nil {
			message, err := inbox.WithdrawBashCompletion(notice.PID, notice.Command, func(message core.InboxMessage) error {
				if message.MailboxID != "" {
					ids = append(ids, message.MailboxID)
				}
				return withdraw()
			})
			if err != nil {
				engine.inboxMu.Unlock()
				return err
			}
			if message != nil {
				rowsChanged = refreshAgentInboxRowsLocked(engine, inbox, session)
			}
			engine.inboxMu.Unlock()
		}
		if !withdrawn {
			if err := withdraw(); err != nil {
				return err
			}
		}
		removed := false
		remove := func(items []QueuedItem) []QueuedItem {
			keep := items[:0]
			for _, item := range items {
				if matches(item) && !removed {
					removed = true
					continue
				}
				keep = append(keep, item)
			}
			return keep
		}
		session.setQueue(LaneSteering, remove(session.steeringItems()))
		session.setQueue(LaneFollowUp, remove(session.followUpItems()))
		w.clearWithdrawnProgressNoteLocked()
		if (removed || rowsChanged) && journal != nil {
			busy := session.Busy || len(session.steeringItems()) != 0 || len(session.followUpItems()) != 0
			err := w.recordInboxQueue(journal, "queue_purged", busy, session.steeringItems(), session.followUpItems())
			return err
		}
		return nil
	})
}

func refreshAgentInboxRows(engine *AgentSessionEngine, inbox *core.SessionInbox, state *SessionCore) bool {
	engine.inboxMu.Lock()
	defer engine.inboxMu.Unlock()
	if engine.inbox != inbox {
		return false
	}
	return refreshAgentInboxRowsLocked(engine, inbox, state)
}

// refreshAgentInboxRowsLocked requires the worker and inbox locks and a live inbox.
func refreshAgentInboxRowsLocked(engine *AgentSessionEngine, inbox *core.SessionInbox, state *SessionCore) bool {
	batch := engine.inboxArrivals
	waiting := map[string]bool{}
	for _, id := range inbox.WaitingIDs() {
		waiting[id] = true
	}
	recovered := len(batch) == 0
	kept := batch[:0]
	for _, m := range batch {
		if waiting[m.ID] {
			kept = append(kept, m)
		}
	}
	batch = kept
	count, _, _ := inbox.Count()
	if recovered && count > 0 {
		batch = inbox.WaitingMessages()
	}
	engine.inboxArrivals = batch
	changed := false
	if len(batch) == 0 || core.EffectiveInboxPriority(batch) == core.InboxPriorityLow {
		before := len(state.steeringItems()) + len(state.followUpItems())
		state.setQueue(LaneSteering, removeInboxRows(state.steeringItems(), "inbox:arrival"))
		state.setQueue(LaneFollowUp, removeInboxRows(state.followUpItems(), "inbox:arrival"))
		changed = before != len(state.steeringItems())+len(state.followUpItems())
	} else {
		preview, text := core.ArrivalNotice(batch, count)
		text = core.AppendInboxPriorityDetails(text, batch)
		for _, lane := range []Lane{LaneSteering, LaneFollowUp} {
			items := state.queueItems(lane)
			for i := range items {
				item := &items[i]
				if item.QueueKey != nil && *item.QueueKey == "inbox:arrival" && (item.Message != text || item.Preview == nil || *item.Preview != preview) {
					changed = rerenderInboxNotice(item, text) || changed
					item.Preview = &preview
				}
			}
			state.setQueue(lane, items)
		}
	}
	if count == 0 {
		before := len(state.steeringItems()) + len(state.followUpItems())
		state.setQueue(LaneSteering, removeInboxRows(state.steeringItems(), InboxReminderQueueKey))
		state.setQueue(LaneFollowUp, removeInboxRows(state.followUpItems(), InboxReminderQueueKey))
		changed = changed || before != len(state.steeringItems())+len(state.followUpItems())
	} else if _, reminder, ok := core.UnreadInboxReminder(inbox.WaitingMessages()); ok {
		for _, lane := range []Lane{LaneSteering, LaneFollowUp} {
			items := state.queueItems(lane)
			for i := range items {
				item := &items[i]
				if item.QueueKey != nil && *item.QueueKey == InboxReminderQueueKey && rerenderInboxNotice(item, reminder) {
					changed = true
				}
			}
			state.setQueue(lane, items)
		}
	} else {
		before := len(state.steeringItems()) + len(state.followUpItems())
		state.setQueue(LaneSteering, removeInboxRows(state.steeringItems(), InboxReminderQueueKey))
		state.setQueue(LaneFollowUp, removeInboxRows(state.followUpItems(), InboxReminderQueueKey))
		changed = changed || before != len(state.steeringItems())+len(state.followUpItems())
	}
	return changed
}
