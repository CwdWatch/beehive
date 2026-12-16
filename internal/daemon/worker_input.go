package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

// AgentDeliveryInput is the validated wire-level part of an agent delivery.
type AgentDeliveryInput struct {
	MessageID    string
	Message      string
	Priority     string
	InboxOnly    bool
	DeliveryMode string
	Sender       json.RawMessage
	SenderName   string
}

// ParseAgentDeliveryInput validates fields whose refusal order is part of the wire contract.
func ParseAgentDeliveryInput(payload json.RawMessage, paused bool) (AgentDeliveryInput, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil && !json.Valid(payload) {
		return AgentDeliveryInput{}, fmt.Errorf("invalid payload: %w", err)
	}
	var result AgentDeliveryInput
	_ = json.Unmarshal(fields["messageId"], &result.MessageID)
	_ = json.Unmarshal(fields["message"], &result.Message)
	if _, err := core.NormalizeAgentSessionMessage(result.Message); err != nil {
		return result, err
	}
	if paused {
		return result, fmt.Errorf("Agent messaging is paused")
	}
	result.Priority = "default"
	if raw, ok := fields["priority"]; ok {
		priority, valid := rawJSONString(raw)
		if !valid || (priority != "low" && priority != "default" && priority != "medium" && priority != "high") {
			return result, fmt.Errorf("priority must be \"low\", \"default\", \"medium\", or \"high\"")
		}
		result.Priority = priority
	}
	_ = json.Unmarshal(fields["inboxOnly"], &result.InboxOnly)
	if result.InboxOnly && result.Priority != "low" {
		return result, fmt.Errorf("Inbox-only agent messages must use low priority")
	}
	result.DeliveryMode = "steer"
	if raw, exists := fields["deliveryMode"]; exists {
		mode, ok := rawJSONString(raw)
		if !ok || (mode != "steer" && mode != "follow_up") {
			return result, fmt.Errorf("deliveryMode must be \"steer\" or \"follow_up\"")
		}
		result.DeliveryMode = mode
	}
	result.Sender = append(json.RawMessage(nil), fields["sender"]...)
	if len(result.Sender) == 0 {
		result.Sender = json.RawMessage("null")
	}
	var sender map[string]json.RawMessage
	_ = json.Unmarshal(result.Sender, &sender)
	result.SenderName = "unknown"
	for _, key := range []string{"sessionName", "sessionId", "activeSessionId", "clientId"} {
		if name, ok := rawJSONString(sender[key]); ok {
			result.SenderName = name
			break
		}
	}
	return result, nil
}

type ReceivingSessionSummary struct {
	ActiveSessionID *string `json:"activeSessionId"`
	SessionID       string  `json:"sessionId"`
	RuntimeKind     *string `json:"runtimeKind"`
	SessionName     *string `json:"sessionName"`
}

// pendingAgentMessages counts inbox deliveries plus queued direct-route markers.
func pendingAgentMessages(waitingInboxCount int, steering, followUp []QueuedItem) int {
	count := waitingInboxCount
	for _, lane := range [][]QueuedItem{steering, followUp} {
		for _, item := range lane {
			if item.AgentMessage != nil {
				count++
			}
		}
	}
	return count
}

// agentMessageReceipt serializes the result of an accepted direct or inbox delivery.
func agentMessageReceipt(id string, target json.RawMessage, message string, lane Lane, queued bool, sender json.RawMessage) json.RawMessage {
	deliveryMode := "steer"
	if lane == LaneFollowUp {
		deliveryMode = "follow_up"
	}
	receipt := map[string]any{"id": id, "source": "agent_message", "target": json.RawMessage(target), "message": message, "deliveryMode": deliveryMode}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if queued {
		receipt["deliveryStatus"] = "queued"
		receipt["queuedAt"] = now
	} else {
		receipt["deliveryStatus"] = "delivered"
		receipt["deliveredAt"] = now
	}
	if len(sender) > 0 && string(sender) != "null" {
		receipt["from"] = json.RawMessage(sender)
	}
	encoded, _ := json.Marshal(receipt)
	return encoded
}

// receivingTarget builds the a2a delivery receipt endpoint from a session summary.
func receivingTarget(summary ReceivingSessionSummary) json.RawMessage {
	active, runtime := "", "top-level"
	if summary.ActiveSessionID != nil {
		active = *summary.ActiveSessionID
	}
	if summary.RuntimeKind != nil {
		runtime = *summary.RuntimeKind
	}
	result := struct {
		ActiveSessionID string  `json:"activeSessionId"`
		SessionID       string  `json:"sessionId"`
		RuntimeKind     string  `json:"runtimeKind"`
		SessionName     *string `json:"sessionName,omitempty"`
	}{active, summary.SessionID, runtime, nil}
	if summary.SessionName != nil && *summary.SessionName != "" {
		result.SessionName = summary.SessionName
	}
	encoded, _ := json.Marshal(result)
	return encoded
}

// HandleAcquireSessionInputPause installs a client-owned lease that parks queued work.
func (w *Worker) HandleAcquireSessionInputPause(payload json.RawMessage) DaemonResponse {
	if err := w.requireCreated("acquire_session_input_pause"); err != nil {
		return responseFailure(nil, "acquire_session_input_pause", err.Error(), nil)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return responseFailure(nil, "acquire_session_input_pause", "invalid payload", nil)
	}
	var activeSessionID, clientID string
	var leaseKey *string
	_ = json.Unmarshal(fields["activeSessionId"], &activeSessionID)
	_ = json.Unmarshal(fields["leaseKey"], &leaseKey)
	_ = json.Unmarshal(fields["clientId"], &clientID)
	if activeSessionID == "" {
		activeSessionID = w.Config.ActiveSessionID
	}
	if leaseKey == nil {
		return responseFailure(nil, "acquire_session_input_pause", "acquire_session_input_pause requires a leaseKey", nil)
	}
	pauseID := w.inputPauses.Acquire(activeSessionID, clientID, *leaseKey)
	w.notifyInboxWork()
	return responseSuccess(nil, "acquire_session_input_pause", map[string]string{"pauseId": pauseID})
}

// HandleReleaseSessionInputPause releases only the matching owner/session lease.
func (w *Worker) HandleReleaseSessionInputPause(payload json.RawMessage) DaemonResponse {
	if err := w.requireCreated("release_session_input_pause"); err != nil {
		return responseFailure(nil, "release_session_input_pause", err.Error(), nil)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return responseFailure(nil, "release_session_input_pause", "invalid payload", nil)
	}
	var activeSessionID, pauseID, clientID string
	_ = json.Unmarshal(fields["activeSessionId"], &activeSessionID)
	_ = json.Unmarshal(fields["pauseId"], &pauseID)
	_ = json.Unmarshal(fields["clientId"], &clientID)
	if activeSessionID == "" {
		activeSessionID = w.Config.ActiveSessionID
	}
	switch w.inputPauses.Release(pauseID, clientID, activeSessionID) {
	case PauseReleased:
		w.notifyInboxWork()
		return responseSuccess(nil, "release_session_input_pause", nil)
	case PauseUnknown:
		return responseSuccess(nil, "release_session_input_pause", nil)
	case PauseOwnedByAnotherClient:
		return responseFailure(nil, "release_session_input_pause", fmt.Sprintf("Session input pause is owned by another client: %s", pauseID), nil)
	default:
		panic("unreachable pause release outcome")
	}
}

// HandleCancelPromptAdmission removes a waiting prompt or aborts its owned turn when requested.
func (w *Worker) HandleCancelPromptAdmission(payload json.RawMessage) DaemonResponse {
	if err := w.requireCreated("cancel_prompt_admission"); err != nil {
		return responseFailure(nil, "cancel_prompt_admission", err.Error(), nil)
	}
	var fields struct {
		AdmissionID string `json:"admissionId"`
		CancelOwned bool   `json:"cancelOwned"`
	}
	if err := json.Unmarshal(payload, &fields); err != nil {
		return responseFailure(nil, "cancel_prompt_admission", "invalid payload", nil)
	}
	w.recoveryMu.Lock()
	loop, release := w.acquireSessionLoop()
	defer release()
	var wasQueued, abortRunning bool
	status := "unknown"
	var completions []chan TurnSettle
	err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return fmt.Errorf("Session is still initializing")
		}
		admissionID := fields.AdmissionID
		admissionStatus, admitted := w.promptAdmissions.status(admissionID)
		_, running := session.RunningAdmissionIDs[admissionID]
		queued := false
		for _, items := range [][]QueuedItem{session.steeringItems(), session.followUpItems()} {
			for _, item := range items {
				if item.AdmissionID != nil && *item.AdmissionID == admissionID {
					queued = true
					break
				}
			}
		}
		wasQueued = admitted && ((admissionStatus == AdmissionWaiting || admissionStatus == AdmissionCancelled) || (fields.CancelOwned && admissionStatus == AdmissionOwned && queued))
		if wasQueued && w.mailbox != nil {
			var ids []string
			for _, items := range [][]QueuedItem{session.steeringItems(), session.followUpItems()} {
				for _, item := range items {
					if item.AdmissionID != nil && *item.AdmissionID == admissionID && item.InputID != "" {
						ids = append(ids, item.InputID)
					}
				}
			}
			if err := w.mailbox.WithdrawMany(ids); err != nil {
				return fmt.Errorf("Could not persist prompt cancellation: %w", err)
			}
		}
		admissionStatus, admitted = w.promptAdmissions.cancel(admissionID)
		if wasQueued {
			remove := func(items []QueuedItem) []QueuedItem {
				out := items[:0]
				for _, item := range items {
					if item.AdmissionID != nil && *item.AdmissionID == admissionID {
						if item.Done != nil {
							completions = append(completions, item.Done)
						}
						continue
					}
					out = append(out, item)
				}
				return out
			}
			session.setQueue(LaneSteering, remove(session.steeringItems()))
			session.setQueue(LaneFollowUp, remove(session.followUpItems()))
			w.promptAdmissions.clear(admissionID)
		}
		abortRunning = admitted && fields.CancelOwned && admissionStatus == AdmissionOwned && running
		if abortRunning {
			session.AbortRequested, session.TurnCancelled = true, true
		}
		if admitted {
			switch admissionStatus {
			case AdmissionWaiting, AdmissionCancelled:
				status = "cancelled"
			case AdmissionOwned:
				status = "owned"
			}
		}
		if wasQueued {
			w.clearWithdrawnProgressNoteLocked()
			close(w.stateChanged)
			w.stateChanged = make(chan struct{})
		}
		return nil
	})
	w.recoveryMu.Unlock()
	if err != nil {
		return responseFailure(nil, "cancel_prompt_admission", err.Error(), nil)
	}
	for _, done := range completions {
		select {
		case done <- TurnSettle{Kind: TurnWithdrawn, Text: "Prompt did not complete"}:
		default:
		}
	}
	var checkpointErr error
	if wasQueued {
		checkpointErr = w.checkpointQueueRecovery(QueueCheckpoint{Operation: "queue_dropped"})
		w.notifyInboxWork()
		w.PushRosterDelta()
	}
	if abortRunning && w.Engine != nil {
		w.Engine.AbortInFlightTurn()
	}
	if checkpointErr != nil {
		return responseFailure(nil, "cancel_prompt_admission", fmt.Sprintf("Prompt cancelled but recovery checkpoint failed: %v", checkpointErr), nil)
	}
	return responseSuccess(nil, "cancel_prompt_admission", map[string]string{"status": status})
}

// HandleWorkerDeliverMessage validates a peer delivery and admits it to the inbox or turn queue.
func (w *Worker) HandleWorkerDeliverMessage(payload json.RawMessage) DaemonResponse {
	const command = "worker_deliver_message"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	w.replacementGate.Lock()
	defer w.replacementGate.Unlock()
	delivery, err := ParseAgentDeliveryInput(payload, w.agentMessages.Paused())
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	lane := LaneSteering
	if delivery.DeliveryMode == "follow_up" {
		lane = LaneFollowUp
	}
	engine, hasEngine := w.Engine.(*AgentSessionEngine)
	var senderMap map[string]json.RawMessage
	_ = json.Unmarshal(delivery.Sender, &senderMap)
	if hasEngine {
		senderActive, _ := rawJSONString(senderMap["activeSessionId"])
		senderSession, _ := rawJSONString(senderMap["sessionId"])
		if engine.MarkChildReply(senderActive) || senderSession != "" && engine.MarkChildReply(senderSession) {
			// Let delivery finish routing before the reply wakes an owed goal.
			defer engine.RetryGoalContinuation()
		}
	}
	inboxOn := hasEngine && inbox_enabled(engine.config.CWD, w.Config.AgentDir)
	var inbox *core.SessionInbox
	if inboxOn {
		inbox = engine.Inbox()
	}
	if delivery.InboxOnly && !inboxOn {
		return responseFailure(nil, command, "Target session inbox is disabled", nil)
	}
	if inboxOn && inbox == nil {
		if delivery.InboxOnly {
			return responseFailure(nil, command, "Target session inbox is unavailable", nil)
		}
		if engine.SessionIsClosed() {
			return responseFailure(nil, command, "Target session is closed", nil)
		}
	}
	var senderParentActive, senderParent string
	_ = json.Unmarshal(senderMap["parentActiveSessionId"], &senderParentActive)
	_ = json.Unmarshal(senderMap["parentSessionId"], &senderParent)
	snapshot := w.coreSnapshot()
	store := snapshot.storeSnapshot()
	if snapshot.storeSlot != nil && store == nil {
		return responseFailure(nil, command, "Session store snapshot is not available", nil)
	}
	var relationship *core.AgentFamilyRelationship
	if (senderParentActive != "" && senderParentActive == snapshot.ActiveSessionID) || (senderParent != "" && store != nil && senderParent == store.SessionID) {
		child := core.AgentFamilyChild
		relationship = &child
	} else if (senderParent != "" && senderParent == valueOr(snapshot.summary.parentSessionID, "")) ||
		(senderParentActive != "" && senderParentActive == valueOr(snapshot.summary.parentActiveSessionID, "")) {
		sibling := core.AgentFamilySibling
		relationship = &sibling
	}
	queued := snapshot.Busy
	activeSessionID := snapshot.ActiveSessionID
	sessionID := activeSessionID
	var sessionName *string
	if store != nil {
		sessionID = store.SessionID
		if store.HasName {
			name := store.Name
			sessionName = &name
		}
	}
	runtimeKind := snapshot.RuntimeKind
	target, _ := json.Marshal(receivingTarget(ReceivingSessionSummary{ActiveSessionID: &activeSessionID, SessionID: sessionID, RuntimeKind: &runtimeKind, SessionName: sessionName}))
	id := delivery.MessageID
	if id == "" {
		id = core.CreateAgentSessionMessageID()
	}
	prompt := core.CreateAgentSessionMessagePrompt(core.AgentMessagePromptPayload{Message: delivery.Message, SenderName: delivery.SenderName, FromRelationship: relationship})
	if inbox != nil {
		meta := map[string]any{"id": id, "from": json.RawMessage(delivery.Sender), "priority": delivery.Priority}
		if relationship != nil {
			meta["relationship"] = relationship.String()
		}
		senderName := delivery.SenderName
		notice := core.InboxNotice{Class: core.InboxClassAgentMessage, Sender: &senderName, Text: prompt, Meta: meta}
		var admissionErr error
		admissionQueued := queued
		closed := engine.SessionIsClosed()
		if closed {
			if delivery.InboxOnly {
				return responseFailure(nil, command, "Target session is closed", nil)
			}
			admissionQueued, admissionErr = w.AdmitClosedSessionInboxNotice(inbox, engine, notice)
		} else if delivery.InboxOnly {
			admissionQueued, admissionErr = w.AdmitInboxNoticeWithoutWake(inbox, engine, notice, lane, engine.SessionIsClosed)
		} else {
			admissionQueued, admissionErr = w.AdmitInboxNotice(inbox, engine, notice, lane, engine.SessionIsClosed)
		}
		if admissionErr != nil {
			return responseFailure(nil, command, admissionErr.Error(), nil)
		}
		if !delivery.InboxOnly && !closed {
			w.emitActionUpdateFresh()
		}
		return responseSuccess(nil, command, agentMessageReceipt(id, target, delivery.Message, lane, admissionQueued, delivery.Sender))
	}
	if delivery.InboxOnly {
		return responseFailure(nil, command, "Target session inbox is unavailable", nil)
	}
	if inboxOn && engine.SessionIsClosed() {
		return responseFailure(nil, command, "Target session is closed", nil)
	}
	row, err := core.CreateAgentSessionMessageRow(core.AgentSessionMessageRowPayload{ID: id, Prompt: prompt, Message: delivery.Message, From: delivery.Sender, FromRelationship: relationship, Target: target, Timestamp: uint64(time.Now().UnixMilli())})
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	custom, err := json.Marshal(row)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	w.recoveryMu.Lock()
	loop, release := w.acquireSessionLoop()
	defer release()
	var duplicate bool
	err = loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return fmt.Errorf("Session is still initializing")
		}
		if w.agentMessages.Paused() {
			return fmt.Errorf("Agent messaging is paused")
		}
		queued = session.Busy
		if err := core.AssertAgentMessageQueueCapacity(len(session.steeringItems())+len(session.followUpItems()), core.DefaultAgentMessageMaxPendingPerSession); err != nil {
			return err
		}
		wasSuspended, ignored := session.QueuedInputSuspended, session.IgnoredBackgroundWakes
		oldSteering, oldFollowUp := append([]QueuedItem(nil), session.steeringItems()...), append([]QueuedItem(nil), session.followUpItems()...)
		session.QueuedInputSuspended = false
		session.IgnoredBackgroundWakes = 0
		preview := core.AgentMessageReceivedPreviewLabel + ": " + delivery.Message
		item := QueuedItem{InputID: id, Message: prompt, Priority: PriorityBackground, Preview: &preview, CustomMessage: custom, AgentMessage: &delivery.Message, QueueVisible: true, Policy: TurnInjected}
		var err error
		duplicate, err = w.acceptQueueInputLocked(&item, lane)
		if err != nil {
			session.QueuedInputSuspended, session.IgnoredBackgroundWakes = wasSuspended, ignored
			return fmt.Errorf("Could not persist agent message: %w", err)
		}
		if duplicate {
			return nil
		}
		session.Enqueue(lane, item)
		operation := "steer_queued"
		if lane == LaneFollowUp {
			operation = "follow_up_queued"
		}
		if journal := w.recoveryJournal; journal != nil && w.mailbox == nil {
			if err := w.recordInboxQueue(journal, operation, true, session.steeringItems(), session.followUpItems()); err != nil {
				session.setQueues(oldSteering, oldFollowUp)
				session.QueuedInputSuspended, session.IgnoredBackgroundWakes = wasSuspended, ignored
				return fmt.Errorf("Could not persist agent message: %w", err)
			}
		}
		return nil
	})
	w.recoveryMu.Unlock()
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	if duplicate {
		return responseSuccess(nil, command, agentMessageReceipt(id, target, delivery.Message, lane, queued, delivery.Sender))
	}
	w.emitActionUpdateFresh()
	w.notifyInboxWork()
	return responseSuccess(nil, command, agentMessageReceipt(id, target, delivery.Message, lane, queued, delivery.Sender))
}

// HandlePrompt validates and admits one prompt into the worker's ordered turn lanes.
func (w *Worker) HandlePrompt(payload json.RawMessage, wait bool) DaemonResponse {
	command := "prompt"
	if wait {
		command = "prompt_and_wait"
	}
	failure := func(message string) DaemonResponse { return responseFailure(nil, command, message, nil) }
	if w == nil || w.Core == nil {
		return failure("Session is still initializing")
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(payload, &fields) != nil {
		return failure("Invalid prompt payload")
	}
	var message, streaming, admissionID string
	_ = json.Unmarshal(fields["message"], &message)
	_ = json.Unmarshal(fields["streamingBehavior"], &streaming)
	_ = json.Unmarshal(fields["admissionId"], &admissionID)
	var expandPromptTemplates *bool
	_ = json.Unmarshal(fields["expandPromptTemplates"], &expandPromptTemplates)
	images := parsePromptImages(payload)
	if message == "" && len(images) == 0 {
		return failure("Prompt cannot be empty")
	}
	custom, err := parseCustomMessage(fields["customMessage"])
	if err != nil {
		return failure(err.Error())
	}
	if IsReservedChildStatusJSON(custom) {
		return failure("Reserved child status custom messages cannot be supplied by clients")
	}
	if isInboxNoticeCustomType(custom) {
		return failure(inboxNoticeIntakeError())
	}
	admissionQueued := false
	if admissionID != "" {
		w.promptAdmissions.register(admissionID)
		defer func() {
			if !admissionQueued {
				w.promptAdmissions.clear(admissionID)
			}
		}()
	}
	w.replacementGate.Lock()
	gateHeld := true
	defer func() {
		if gateHeld {
			w.replacementGate.Unlock()
		}
	}()
	w.recoveryMu.Lock()
	loop, release := w.acquireSessionLoop()
	defer release()
	var busy, duplicate bool
	var done chan TurnSettle
	if wait {
		done = make(chan TurnSettle, 1)
	}
	err = loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || !session.Created {
			return fmt.Errorf("Session is still initializing")
		}
		if session.ShutdownRequested {
			return fmt.Errorf("Session is shutting down")
		}
		wasSuspended := session.QueuedInputSuspended
		if session.QueuedInputSuspended && !session.Busy {
			var streamingBehavior *string
			if err := json.Unmarshal(fields["streamingBehavior"], &streamingBehavior); err != nil || streamingBehavior == nil {
				return fmt.Errorf("%s", QueuedInputSuspended)
			}
			session.QueuedInputSuspended = false
		}
		busy = session.Busy
		lane := LaneSteering
		if streaming != "steer" && busy {
			lane = LaneFollowUp
		}
		item := QueuedItem{InputID: admissionID, Message: message, Priority: PriorityHuman, CustomMessage: custom, Images: images, Policy: TurnDirect, SkipPromptTemplates: expandPromptTemplates != nil && !*expandPromptTemplates, Done: done}
		if admissionID != "" {
			if !w.promptAdmissions.commit(admissionID) {
				return fmt.Errorf("Prompt admission was cancelled.")
			}
			item.AdmissionID = &admissionID
		}
		if custom != nil {
			item.Priority = PriorityBackground
		}
		if busy {
			item.Policy = TurnQueued
			item.QueueVisible = true
		}
		var err error
		duplicate, err = w.acceptQueueInputLocked(&item, lane)
		if err != nil {
			session.QueuedInputSuspended = wasSuspended
			return fmt.Errorf("Could not persist prompt: %w", err)
		}
		if duplicate {
			return nil
		}
		oldSteering, oldFollowUp := append([]QueuedItem(nil), session.steeringItems()...), append([]QueuedItem(nil), session.followUpItems()...)
		session.Enqueue(lane, item)
		operation := "steer_queued"
		if lane == LaneFollowUp {
			operation = "follow_up_queued"
		}
		if journal := w.recoveryJournal; journal != nil && w.mailbox == nil {
			if err := w.recordInboxQueue(journal, operation, true, session.steeringItems(), session.followUpItems()); err != nil {
				session.setQueues(oldSteering, oldFollowUp)
				session.QueuedInputSuspended = wasSuspended
				return fmt.Errorf("Could not persist prompt: %w", err)
			}
		}
		admissionQueued = admissionID != ""
		close(w.stateChanged)
		w.stateChanged = make(chan struct{})
		return nil
	})
	w.recoveryMu.Unlock()
	if err != nil {
		return failure(err.Error())
	}
	if duplicate {
		return responseSuccess(nil, command, nil)
	}
	w.replacementGate.Unlock()
	gateHeld = false
	if busy {
		w.emitActionUpdateFresh()
	}
	select {
	case w.Work <- struct{}{}:
	default:
	}
	if !wait {
		return responseSuccess(nil, command, nil)
	}
	settle := <-done
	if wireErr, failed := settle.WireError(); failed {
		return responseFailure(nil, command, wireErr, nil)
	}
	return responseSuccess(nil, command, nil)
}

// HandleQueue admits a visible steering or follow-up item.
func (w *Worker) HandleQueue(payload json.RawMessage, lane Lane) DaemonResponse {
	command := "steer"
	if lane == LaneFollowUp {
		command = "follow_up"
	}
	failure := func(message string) DaemonResponse { return responseFailure(nil, command, message, nil) }
	if err := w.requireCreated(command); err != nil {
		return failure(err.Error())
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(payload, &fields) != nil {
		return failure("Invalid queue payload")
	}
	var message, inputID string
	_ = json.Unmarshal(fields["message"], &message)
	_ = json.Unmarshal(fields["admissionId"], &inputID)
	custom, err := parseCustomMessage(fields["customMessage"])
	if err != nil {
		return failure(err.Error())
	}
	if IsReservedChildStatusJSON(custom) {
		var nonce string
		_ = json.Unmarshal(fields["rlmNoticeNonce"], &nonce)
		if !ConsumeChildStatusNoticeCapability(nonce) {
			return failure(ReservedIntakeError())
		}
		if w.routeChildStatusNotice(custom, lane) {
			w.resumeQueuedInput()
			return responseSuccess(nil, command, map[string]any{"queued": true})
		}
	}
	if isInboxNoticeCustomType(custom) {
		return failure(inboxNoticeIntakeError())
	}
	images := parsePromptImages(payload)
	w.replacementGate.Lock()
	defer w.replacementGate.Unlock()
	w.recoveryMu.Lock()
	loop, release := w.acquireSessionLoop()
	defer release()
	var duplicate bool
	err = loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || !session.Created {
			return fmt.Errorf("Session is still initializing")
		}
		wasSuspended := session.QueuedInputSuspended
		oldSteering, oldFollowUp := append([]QueuedItem(nil), session.steeringItems()...), append([]QueuedItem(nil), session.followUpItems()...)
		session.QueuedInputSuspended = false
		item := QueuedItem{InputID: inputID, Message: message, Priority: PriorityHuman, CustomMessage: custom, Images: images, QueueVisible: true, Policy: TurnQueued}
		if custom != nil {
			item.Priority = PriorityBackground
		}
		var err error
		duplicate, err = w.acceptQueueInputLocked(&item, lane)
		if err != nil {
			session.QueuedInputSuspended = wasSuspended
			return fmt.Errorf("Could not persist queued input: %w", err)
		}
		if duplicate {
			return nil
		}
		session.Enqueue(lane, item)
		if journal := w.recoveryJournal; journal != nil && w.mailbox == nil {
			if err := w.recordInboxQueue(journal, command+"_queued", true, session.steeringItems(), session.followUpItems()); err != nil {
				session.setQueues(oldSteering, oldFollowUp)
				session.QueuedInputSuspended = wasSuspended
				return fmt.Errorf("Could not persist queued input: %w", err)
			}
		}
		close(w.stateChanged)
		w.stateChanged = make(chan struct{})
		return nil
	})
	w.recoveryMu.Unlock()
	if err != nil {
		return failure(err.Error())
	}
	if duplicate {
		return responseSuccess(nil, command, map[string]any{"queued": true})
	}
	select {
	case w.Work <- struct{}{}:
	default:
	}
	return responseSuccess(nil, command, map[string]any{"queued": true})
}

func (w *Worker) routeChildStatusNotice(custom json.RawMessage, lane Lane) bool {
	engine, ok := w.Engine.(*AgentSessionEngine)
	if !ok || !inbox_enabled(engine.config.CWD, w.Config.AgentDir) {
		return false
	}
	inbox := engine.Inbox()
	if inbox == nil {
		return false
	}
	notice, ok := core.ChildStatusNoticeFields(custom)
	if !ok {
		return false
	}
	_, err := w.AdmitInboxNotice(inbox, engine, notice, lane, engine.SessionIsClosed)
	if err != nil {
		return false
	}
	w.emitActionUpdateFresh()
	return true
}

// HandleAbort cancels the active turn and parks queue-visible inputs.
func (w *Worker) HandleAbort() DaemonResponse {
	if err := w.requestAbort(false); err != nil {
		return responseFailure(nil, "abort", err.Error(), nil)
	}
	return responseSuccess(nil, "abort", nil)
}

// HandleAbortAndSendQueued resumes preserved queue-visible work after aborting the active turn.
func (w *Worker) HandleAbortAndSendQueued() DaemonResponse {
	if err := w.requestAbort(true); err != nil {
		return responseFailure(nil, "abort_and_send_queued", err.Error(), nil)
	}
	return responseSuccess(nil, "abort_and_send_queued", nil)
}

func (w *Worker) requestAbort(sendQueued bool) error {
	if w == nil {
		return nil
	}
	w.recoveryMu.Lock()
	loop, release := w.acquireSessionLoop()
	defer release()
	var cancel context.CancelFunc
	var resume, present bool
	var completions []chan TurnSettle
	err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return nil
		}
		present = true
		var ids []string
		visible := 0
		for _, lane := range [][]QueuedItem{session.steeringItems(), session.followUpItems()} {
			for _, item := range lane {
				if item.QueueVisible {
					visible++
				} else if item.InputID != "" {
					ids = append(ids, item.InputID)
				}
			}
		}
		resume = sendQueued && !session.ShutdownRequested && visible > 0
		var sessionID string
		var sessionFile *string
		if session.Store != nil {
			sessionID, sessionFile = session.Store.Header.ID, &session.Store.Path
		}
		journal := w.recoveryJournal
		if journal != nil {
			if err := journal.RecordQueueState(session.ActiveSessionID, sessionID, sessionFile, session.Busy || visible > 0, "queue_purged", !resume); err != nil {
				return fmt.Errorf("could not persist abort suspension: %w", err)
			}
		}
		if w.mailbox != nil {
			if err := w.mailbox.WithdrawMany(ids); err != nil {
				if journal != nil {
					rollbackErr := journal.RecordQueueState(session.ActiveSessionID, sessionID, sessionFile, session.Busy || len(session.steeringItems()) != 0 || len(session.followUpItems()) != 0, "abort_rollback", session.QueuedInputSuspended)
					if rollbackErr != nil {
						err = errors.Join(err, fmt.Errorf("restore suspension state: %w", rollbackErr))
					}
				}
				return fmt.Errorf("could not persist abort: %w", err)
			}
		}
		session.AbortRequested = true
		session.TurnCancelled = true
		session.QueuedInputSuspended = true
		cancel = w.turnCancel
		cancelInvisible := func(lane []QueuedItem) []QueuedItem {
			kept := make([]QueuedItem, 0, len(lane))
			for _, item := range lane {
				if item.QueueVisible {
					kept = append(kept, item)
					continue
				}
				if item.AdmissionID != nil {
					w.promptAdmissions.clear(*item.AdmissionID)
				}
				if item.Done != nil {
					completions = append(completions, item.Done)
				}
			}
			return kept
		}
		session.setQueue(LaneSteering, cancelInvisible(session.steeringItems()))
		session.setQueue(LaneFollowUp, cancelInvisible(session.followUpItems()))
		if sendQueued {
			armed := false
			session.mutateQueue(LaneSteering, func(steering []QueuedItem) {
				for i := range steering {
					item := &steering[i]
					if item.QueueVisible && item.AgentMessage == nil && len(item.CustomMessage) == 0 {
						item.ForcedBatch = true
						armed = true
					}
				}
			})
			if armed {
				session.ForcedAllSteering = true
			}
		}
		if resume {
			session.QueuedInputSuspended = false
		}
		w.clearWithdrawnProgressNoteLocked()
		close(w.stateChanged)
		w.stateChanged = make(chan struct{})
		return nil
	})
	w.recoveryMu.Unlock()
	if err != nil {
		return err
	}
	if !present {
		return nil
	}
	for _, done := range completions {
		select {
		case done <- TurnSettle{Kind: TurnWithdrawn, Text: PromptAbortedBeforeDelivery}:
		default:
		}
	}
	if engine, ok := w.Engine.(interface{ AbortCompaction() bool }); ok {
		engine.AbortCompaction()
	}
	if cancel != nil {
		cancel()
	}
	if w.Engine != nil {
		w.Engine.AbortInFlightTurn()
	}
	if resume {
		select {
		case w.Work <- struct{}{}:
		default:
		}
	}
	return nil
}

// HandleClearQueue removes pending inputs and settles their synchronous waiters.
func (w *Worker) HandleClearQueue() DaemonResponse {
	const command = "clear_queue"
	fail := func(text string) DaemonResponse { return responseFailure(nil, command, text, nil) }
	if w == nil || w.Core == nil {
		return fail("Session is still initializing")
	}
	w.recoveryMu.Lock()
	loop, release := w.acquireSessionLoop()
	defer release()
	var dropped []json.RawMessage
	var completions []chan TurnSettle
	var steeringText, followText []string
	var receiver string
	var eventErr error
	err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || !session.Created {
			return fmt.Errorf("Session is still initializing")
		}
		if w.mailbox != nil {
			var ids []string
			inboxIDs := make(map[string]bool)
			for _, lane := range [][]QueuedItem{session.steeringItems(), session.followUpItems()} {
				for _, item := range lane {
					if item.InputID != "" {
						ids = append(ids, item.InputID)
					}
					if item.QueueKey != nil && *item.QueueKey == InboxArrivalQueueKey {
						for _, id := range item.InputIDs {
							inboxIDs[id] = true
						}
					}
					for _, id := range item.reminderIDs {
						inboxIDs[id] = true
					}
				}
			}
			if len(inboxIDs) > 0 {
				// Silent mail can piggyback on an unrelated wake without being queued itself.
				for _, input := range w.mailbox.Pending() {
					if input.Kind != "inbox" || !inboxIDs[input.ID] {
						continue
					}
					var saved mailboxInboxNotice
					if err := json.Unmarshal(input.Message, &saved); err != nil {
						return fmt.Errorf("decode inbox input %s: %w", input.ID, err)
					}
					if saved.WithoutWake || saved.Notice.Priority() == core.InboxPriorityLow {
						delete(inboxIDs, input.ID)
						continue
					}
					ids = append(ids, input.ID)
				}
			}
			if err := w.mailbox.WithdrawMany(ids); err != nil {
				return fmt.Errorf("Could not persist queue clear: %w", err)
			}
			if engine, ok := w.Engine.(*AgentSessionEngine); ok && len(inboxIDs) > 0 {
				engine.inboxMu.Lock()
				if inbox := engine.inbox; inbox != nil {
					inbox.WithdrawMailboxIDs(inboxIDs)
					engine.inboxArrivals = slices.DeleteFunc(engine.inboxArrivals, func(m core.InboxMessage) bool { return inboxIDs[m.MailboxID] })
				}
				engine.inboxMu.Unlock()
			}
		}
		drain := func(lane []QueuedItem) []string {
			messages := make([]string, 0, len(lane))
			for _, item := range lane {
				messages = append(messages, item.Message)
				if item.AgentMessage != nil {
					dropped = append(dropped, item.CustomMessage)
				}
				if item.AdmissionID != nil {
					w.promptAdmissions.clear(*item.AdmissionID)
				}
				if item.Done != nil {
					completions = append(completions, item.Done)
				}
			}
			return messages
		}
		steeringText, followText = drain(session.steeringItems()), drain(session.followUpItems())
		session.setQueues(nil, nil)
		session.ForcedAllSteering = false
		receiver = w.Config.ActiveSessionID
		if store := session.Store; store != nil {
			if name := store.SessionName(); name != nil && *name != "" {
				receiver = *name
			}
		}
		snapshot := sessionSnapshot(session)
		eventErr = w.prepareActionUpdateLocked(session, &snapshot)
		w.clearWithdrawnProgressNoteLocked()
		close(w.stateChanged)
		w.stateChanged = make(chan struct{})
		return nil
	})
	w.recoveryMu.Unlock()
	if err != nil {
		return fail(err.Error())
	}
	for _, done := range completions {
		select {
		case done <- TurnSettle{Kind: TurnWithdrawn, Text: QueuedPromptDeleted}:
		default:
		}
	}
	checkpointErr := w.checkpointQueueRecovery(QueueCheckpoint{Operation: "queue_purged"})
	w.notifyInboxWork()
	for _, row := range dropped {
		var message struct {
			Details struct {
				From struct {
					ActiveSessionID string `json:"activeSessionId"`
				} `json:"from"`
				Message string `json:"message"`
			} `json:"details"`
		}
		if json.Unmarshal(row, &message) != nil || message.Details.From.ActiveSessionID == "" {
			continue
		}
		const opening = "Your agent message was cleared from "
		const ending = "'s queue before delivery: "
		label := []rune(receiver)
		budget := core.DefaultAgentMessageMaxChars - len([]rune(opening)) - len([]rune(ending))
		if len(label) > budget {
			label = label[:budget]
		}
		prefix := opening + string(label) + ending
		body := []rune(message.Details.Message)
		budget = core.DefaultAgentMessageMaxChars - len([]rune(prefix))
		if len(body) > budget {
			body = body[:budget]
		}
		target := message.Details.From.ActiveSessionID
		command := map[string]any{"type": "send_message", "targetActiveSessionId": target, "message": prefix + string(body), "fromActiveSessionId": w.Config.ActiveSessionID, "agentOrigin": true}
		go func() {
			if _, err := NewSupervisorLink(w.Config.SupervisorSocketPath).RequestSuccess(command, time.Duration(SendMessageWorkerRequestTimeoutMS)*time.Millisecond); err != nil {
				log.Printf("cleared agent-message bounce to %s failed: %v", target, err)
			}
		}()
	}
	if err := errors.Join(eventErr, checkpointErr); err != nil {
		return fail(fmt.Sprintf("Queue cleared but could not fully persist or publish it: %v", err))
	}
	data := map[string]any{"steering": steeringText, "followUp": followText}
	return responseSuccess(nil, command, data)
}

// HandleAbortAndClearQueue withdraws queued input and cancels the active turn.
func (w *Worker) HandleAbortAndClearQueue() DaemonResponse {
	cleared := w.HandleClearQueue()
	if !cleared.Success {
		return cleared
	}
	if err := w.requestAbort(false); err != nil {
		return responseFailure(nil, "abort_and_clear_queue", err.Error(), nil)
	}
	return responseSuccess(nil, "abort_and_clear_queue", cleared.Data)
}

// HandleGetQueue reports the current human-readable queue previews.
func (w *Worker) HandleGetQueue() DaemonResponse {
	const command = "get_queue"
	fail := func(text string) DaemonResponse { return responseFailure(nil, command, text, nil) }
	if err := w.requireCreated(command); err != nil {
		return fail(err.Error())
	}
	actions := w.coreSnapshot().queueView
	steering, followUp := []string{}, []string{}
	if actions != nil {
		steering = append(steering, actions.Steering...)
		followUp = append(followUp, actions.FollowUps...)
	}
	return responseSuccess(nil, command, map[string]any{"steering": steering, "followUp": followUp})
}

// HandleResumeQueue releases the parked input lanes and wakes the turn pump.
func (w *Worker) HandleResumeQueue() DaemonResponse {
	const command = "resume_queue"
	fail := func(text string) DaemonResponse { return responseFailure(nil, command, text, nil) }
	if w == nil {
		return fail("Session is still initializing")
	}
	w.recoveryMu.Lock()
	loop, release := w.acquireSessionLoop()
	defer release()
	hasQueue := false
	var checkpointErr error
	err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || !session.Created {
			return fmt.Errorf("Session is still initializing")
		}
		if session.ShutdownRequested {
			return fmt.Errorf("Session is shutting down")
		}
		hasQueue = len(session.steeringItems()) > 0 || len(session.followUpItems()) > 0
		if journal := w.recoveryJournal; journal != nil && session.QueuedInputSuspended && !session.Busy {
			var sessionID string
			var sessionFile *string
			if session.Store != nil {
				sessionID, sessionFile = session.Store.Header.ID, &session.Store.Path
			}
			if err := journal.RecordQueueState(session.ActiveSessionID, sessionID, sessionFile, hasQueue, "queue_resumed", false); err != nil {
				checkpointErr = err
				return err
			}
		}
		session.QueuedInputSuspended = false
		session.AbortRequested = false
		session.TurnCancelled = false
		return nil
	})
	w.recoveryMu.Unlock()
	if checkpointErr != nil {
		log.Printf("beehive: queue resume checkpoint failed: %v", checkpointErr)
		return fail("Could not persist queue resume state")
	}
	if err != nil {
		return fail(err.Error())
	}
	w.wakeQueuedInput()
	if !hasQueue {
		snapshot := w.coreSnapshot()
		if snapshot.SteeringCount == 0 && snapshot.FollowUpCount == 0 {
			return fail("No queued work to resume")
		}
	}
	w.notifyInboxWork()
	return responseSuccess(nil, command, nil)
}

// HandleSetQueueMode updates live queue delivery and persists the selected mode.
func (w *Worker) HandleSetQueueMode(command string, payload json.RawMessage) DaemonResponse {
	fail := func(text string) DaemonResponse { return responseFailure(nil, command, text, nil) }
	if w == nil || (command != "set_steering_mode" && command != "set_follow_up_mode") {
		return fail("Session is still initializing")
	}
	var request struct {
		Mode string `json:"mode"`
	}
	if json.Unmarshal(payload, &request) != nil || (request.Mode != "all" && request.Mode != "one-at-a-time") {
		return fail(command + " requires mode \"all\" or \"one-at-a-time\"")
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	var steering, followUp, cwd string
	if err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || !session.Created {
			return fmt.Errorf("Session is still initializing")
		}
		if command == "set_steering_mode" {
			session.SteeringMode = request.Mode
		} else {
			session.FollowUpMode = request.Mode
		}
		steering, followUp, cwd = session.SteeringMode, session.FollowUpMode, session.CWD
		return nil
	}); err != nil {
		return fail(err.Error())
	}
	storage := core.NewFileSettingsStorage(cwd, w.Config.AgentDir)
	key := "steeringMode"
	if command == "set_follow_up_mode" {
		key = "followUpMode"
	}
	var updateErr error
	err := storage.WithLock(core.SettingsScopeGlobal, func(existing *string) *string {
		settings := map[string]json.RawMessage{}
		if existing != nil && *existing != "" {
			if updateErr = json.Unmarshal([]byte(*existing), &settings); updateErr != nil {
				return nil
			}
		}
		encoded, _ := json.Marshal(request.Mode)
		settings[key] = encoded
		var data []byte
		data, updateErr = json.MarshalIndent(settings, "", "  ")
		if updateErr != nil {
			return nil
		}
		content := string(data)
		return &content
	})
	if err != nil {
		return fail(err.Error())
	}
	if updateErr != nil {
		return fail(updateErr.Error())
	}
	if w.Engine != nil {
		w.Engine.SetQueueModes(steering, followUp)
	}
	return responseSuccess(nil, command, nil)
}

const restartContinuationPrompt = "The daemon restarted. Continue the interrupted task from the saved transcript and restored tool/kernel state. Inspect current state before retrying commands when needed."

// HandleShutdown closes worker admission and settles the active turn before replying.
func (w *Worker) HandleShutdown(ctx context.Context, payload json.RawMessage) (reply DaemonResponse) {
	const command = "shutdown"
	fail := func(text string) DaemonResponse { return responseFailure(nil, command, text, nil) }
	if w == nil {
		return fail("Session is still initializing")
	}
	for {
		w.shutdownMu.Lock()
		if w.shutdownComplete {
			w.shutdownMu.Unlock()
			return responseSuccess(nil, command, nil)
		}
		if running := w.shutdownAttempt; running != nil {
			w.shutdownMu.Unlock()
			select {
			case <-running:
				continue
			case <-ctx.Done():
				return fail(ctx.Err().Error())
			}
		}
		w.shutdownAttempt = make(chan struct{})
		w.shutdownMu.Unlock()
		break
	}
	defer func() {
		w.shutdownMu.Lock()
		w.shutdownComplete = reply.Success
		close(w.shutdownAttempt)
		w.shutdownAttempt = nil
		w.shutdownMu.Unlock()
	}()
	loop, releaseLoop := w.acquireSessionLoop()
	defer releaseLoop()
	var request struct {
		DaemonShutdown bool `json:"daemonShutdown"`
	}
	_ = json.Unmarshal(payload, &request)
	if engine, ok := w.Engine.(*AgentSessionEngine); ok {
		engine.MarkSessionClosed()
	}
	w.sideQuestions.AbortAllAndSettle(SideQuestionSettleTimeout)
	if w.Events != nil {
		w.Events.Send(SessionEventFrame([]byte(`{"type":"session_closed"}`)))
	}
	var interrupted bool
	var cancel, cancelNavigation context.CancelFunc
	if err := loop.Do(context.Background(), func(core *SessionCore) error {
		if core == nil {
			return fmt.Errorf("Session is still initializing")
		}
		interrupted = core.Busy && !core.AbortRequested && !core.TurnCompleted
		core.ShutdownRequested = true
		core.AbortRequested = true
		cancel, cancelNavigation = w.turnCancel, w.branchSummaryCancel
		close(w.stateChanged)
		w.stateChanged = make(chan struct{})
		return nil
	}); err != nil {
		return fail(err.Error())
	}
	w.shutdownMu.Lock()
	w.shutdownInterrupted = w.shutdownInterrupted || interrupted
	w.shutdownMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if w.userBash != nil {
		settleCtx, settleCancel := context.WithTimeout(ctx, 5*time.Second)
		settled := w.userBash.AbortAndSettle(settleCtx)
		settleCancel()
		if !settled {
			slogDaemonError("user bash did not settle before shutdown", fmt.Errorf("settle budget expired"))
		}
	}
	if engine, ok := w.Engine.(interface{ AbortCompaction() bool }); ok {
		engine.AbortCompaction()
	}
	if cancelNavigation != nil {
		cancelNavigation()
	}
	if w.Engine != nil {
		w.Engine.AbortInFlightTurn()
	}
	select {
	case w.Work <- struct{}{}:
	default:
	}
	if err := w.WaitForSettled(ctx); err != nil {
		return fail(err.Error())
	}
	if err := w.stop(ctx); err != nil {
		return fail(err.Error())
	}
	if request.DaemonShutdown {
		w.shutdownMu.Lock()
		wasInterrupted := w.shutdownInterrupted
		w.shutdownMu.Unlock()
		var continueTurn bool
		if _, err := w.lockAdmissionRecovery(ctx); err != nil {
			return fail(err.Error())
		}
		err := loop.Do(context.Background(), func(core *SessionCore) error {
			continueTurn = wasInterrupted && !core.TurnCompleted
			if continueTurn {
				item := QueuedItem{Message: restartContinuationPrompt, Priority: PriorityHuman, Policy: TurnDirect}
				if _, err := w.acceptQueueInputLocked(&item, LaneSteering); err != nil {
					return fmt.Errorf("persist restart continuation: %w", err)
				}
				core.setQueue(LaneSteering, append([]QueuedItem{item}, core.steeringItems()...))
			}
			return nil
		})
		w.recoveryMu.Unlock()
		if err != nil {
			return fail(err.Error())
		}
		w.shutdownMu.Lock()
		w.shutdownInterrupted = false
		w.shutdownMu.Unlock()
		if continueTurn {
			w.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: "prompt_accepted"})
		}
	}
	if engine, ok := w.Engine.(interface{ CloseRlmChildren(string) error }); ok {
		if err := engine.CloseRlmChildren(string(ChildCloseShutdown)); err != nil {
			slogDaemonError("close RLM children during shutdown", err)
		}
	}
	if engine, ok := w.Engine.(*AgentSessionEngine); ok {
		engine.Close()
	}
	if engine, ok := w.Engine.(interface{ DisposeKernel(context.Context) error }); ok {
		if err := engine.DisposeKernel(ctx); err != nil {
			slogDaemonError("dispose worker kernel during shutdown", err)
		}
	}
	if w.sessionLease != nil {
		w.sessionLease.Release()
		w.sessionLease = nil
	}
	w.herdr.Release()
	if err := w.RecordShutdownRecovery(); err != nil {
		return fail(err.Error())
	}
	if !w.waitConnectionFlush(w.Events.CurrentSeq(), 2*time.Second) {
		slogDaemonError("shutdown proceeded with an unflushed connection frame", nil)
	}
	return responseSuccess(nil, command, nil)
}

// HandleUpdateSnapshot persists the current queue lanes and returns worker state.
func (w *Worker) HandleUpdateSnapshot() DaemonResponse {
	const command = "update_snapshot"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	core := w.Snapshot()
	var sessionID any
	var sessionFile any
	if core.Store != nil {
		sessionID = core.Store.Header.ID
		sessionFile = core.Store.Path
	}
	messages := func(items []QueuedItem) []string {
		out := make([]string, 0, len(items))
		for _, item := range items {
			out = append(out, item.Message)
		}
		return out
	}
	data := map[string]any{"activeSessionId": core.ActiveSessionID, "sessionId": sessionID, "sessionFile": sessionFile, "cwd": core.CWD, "generation": core.Generation, "runtimeMetadata": map[string]any{"kind": core.RuntimeKind, "rlmChildId": core.RLMChildID, "parentSessionId": core.ParentSessionID, "rlmDepth": core.RLMDepth}, "queue": map[string]any{"actions": sessionSnapshot(&core), "steering": messages(core.steeringItems()), "followUps": messages(core.followUpItems())}, "busy": core.Busy, "compacting": core.Compacting}
	return responseSuccess(nil, command, data)
}

const sessionRenamedCustomType = "session_renamed"

// HandleRename persists the session name and announces the change to listeners.
func (w *Worker) HandleRename(command string, payload json.RawMessage) DaemonResponse {
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var request struct {
		Name      string `json:"name"`
		RenamedBy string `json:"renamedBy"`
	}
	_ = json.Unmarshal(payload, &request)
	name := request.Name
	if strings.TrimSpace(name) == "" {
		return responseFailure(nil, command, "Session name cannot be empty", nil)
	}
	w.replacementGate.Lock()
	defer w.replacementGate.Unlock()
	loop, release := w.acquireSessionLoop()
	defer release()
	var noticeErr error
	err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || !session.Created {
			return fmt.Errorf("Session is still initializing")
		}
		var previous *string
		if store := session.Store; store != nil {
			previous = store.SessionName()
			if _, err := store.PersistEntry("session_info", sessionEntryFields(map[string]any{"name": name}), NowISO()); err != nil {
				return err
			}
		}
		var notice map[string]any
		if previous != nil && *previous != name {
			content := fmt.Sprintf("Session renamed `%s` -> `%s`", *previous, name)
			if request.RenamedBy == "parent" {
				content += " by parent"
			}
			notice = map[string]any{"customType": sessionRenamedCustomType, "content": content, "display": true}
			if store := session.Store; store != nil {
				_, noticeErr = store.persistEntryOrdered("custom_message", sessionEntryFields(map[string]any{"customType": sessionRenamedCustomType, "content": content, "display": true, "details": nil}), []string{"customType", "content", "display", "details"}, NowISO())
			}
		}
		event, err := json.Marshal(map[string]any{"type": "session_info_changed", "name": name})
		if err == nil {
			err = w.enqueueSessionEventLocked(session, event)
		}
		if err != nil {
			noticeErr = errors.Join(noticeErr, err)
		}
		if notice != nil {
			for _, eventType := range []string{"message_start", "message_end"} {
				event, err := json.Marshal(map[string]any{"type": eventType, "message": notice})
				if err == nil {
					err = w.enqueueSessionEventLocked(session, event)
				}
				if err != nil {
					noticeErr = errors.Join(noticeErr, err)
				}
			}
		}
		return nil
	})
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	summary, ok := w.publishedSessionSummary()
	if !ok {
		return responseFailure(nil, command, "Session renamed but its summary is unavailable", nil)
	}
	if engine, ok := w.Engine.(*AgentSessionEngine); ok {
		var value map[string]any
		if raw, err := json.Marshal(summary); err == nil && json.Unmarshal(raw, &value) == nil {
			engine.SetSessionSummary(value)
		}
	}
	if noticeErr != nil {
		return responseFailure(nil, command, fmt.Sprintf("Session renamed but could not fully persist or publish its notice: %v", noticeErr), nil)
	}
	return responseSuccess(nil, command, summary)
}

// HandleGetLastAssistantText returns the newest non-empty assistant message text.
func (w *Worker) HandleGetLastAssistantText() DaemonResponse {
	const command = "get_last_assistant_text"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	snapshot := w.coreSnapshot()
	var view *sessionFileSnapshot
	if snapshot.storeSlot != nil {
		view = snapshot.storeSlot.Load()
	}
	if view == nil {
		return responseFailure(nil, command, "Session is still initializing", nil)
	}
	var text any
	messages := view.detachedSessionFile().Messages()
	for i := len(messages) - 1; i >= 0; i-- {
		var message map[string]json.RawMessage
		if json.Unmarshal(messages[i], &message) != nil {
			continue
		}
		var role string
		if json.Unmarshal(message["role"], &role) != nil || role != "assistant" {
			continue
		}
		value := ContentToText(message["content"])
		if value != "" {
			text = value
			break
		}
	}
	return responseSuccess(nil, command, map[string]any{"text": text})
}

// HandleGetSessionHeader returns the persisted session header line.
func (w *Worker) HandleGetSessionHeader() DaemonResponse {
	const command = "get_session_header"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	snapshot := w.coreSnapshot()
	var view *sessionFileSnapshot
	if snapshot.storeSlot != nil {
		view = snapshot.storeSlot.Load()
	}
	if view == nil {
		return responseFailure(nil, command, "Session is still initializing", nil)
	}
	header, err := SessionHeaderLine(view.header)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	return responseSuccess(nil, command, map[string]any{"header": json.RawMessage(header)})
}

// HandleGetSessionStats computes transcript counts and context usage.
func (w *Worker) HandleGetSessionStats() DaemonResponse {
	const command = "get_session_stats"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var window *uint64
	if engine, ok := w.Engine.(interface{ ModelContextWindow() *uint64 }); ok {
		window = engine.ModelContextWindow()
	}
	snapshot := w.coreSnapshot()
	var view *sessionFileSnapshot
	if snapshot.storeSlot != nil {
		view = snapshot.storeSlot.Load()
	}
	if view == nil {
		return responseFailure(nil, command, "Session is still initializing", nil)
	}

	stats := SessionStats(view.detachedSessionFile(), window)
	if usage, ok := stats["contextUsage"].(map[string]any); ok {
		stats["contextUsage"] = contextUsageWire(usage)
	}
	return responseSuccess(nil, command, sessionStatsWire(stats))
}

// HandleGetMessages returns the persisted transcript or a bounded branch page.
func (w *Worker) HandleGetMessages(payload json.RawMessage) DaemonResponse {
	const command = "get_messages"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	page := transcriptPage(payload)
	var request struct {
		Capabilities []string        `json:"capabilities"`
		HistoryLeaf  json.RawMessage `json:"historyLeafId"`
	}
	_ = json.Unmarshal(payload, &request)
	elide := WantsImageElision(request.Capabilities)
	snapshot := w.coreSnapshot()
	var view *sessionFileSnapshot
	if snapshot.storeSlot != nil {
		view = snapshot.storeSlot.Load()
	}
	if snapshot.storeSlot != nil && view == nil {
		return responseFailure(nil, command, "Session store snapshot is not available", nil)
	}
	var store *SessionFile
	if view != nil {
		store = view.detachedSessionFile()
	}
	if page == nil {
		messages := []json.RawMessage{}
		if store != nil {
			for _, message := range store.Messages() {
				messages = append(messages, cloneRaw(message))
			}
		}
		if elide {
			ElideSnapshotImagePayloads(messages)
		}
		return responseSuccess(nil, command, map[string]any{"messages": messages})
	}
	if store == nil {
		return responseFailure(nil, command, "History branch changed", nil)
	}
	if page.ReadsHistory() && view.windowed {
		path := view.Path
		full, err := OpenSessionFile(path)
		if err != nil {
			return responseFailure(nil, command, err.Error(), nil)
		}
		current := w.coreSnapshot()
		if current.storeSlot != snapshot.storeSlot {
			return responseFailure(nil, command, "History branch changed", nil)
		}
		view = current.storeSlot.Load()
		if view == nil || view.Path != path {
			return responseFailure(nil, command, "History branch changed", nil)
		}
		if view.windowed {
			full.mergeWindowTail(view.entries[view.windowLoadedEntries:])
			full.LeafID, full.leafCleared = view.LeafID, !view.HasActiveLeaf
			store = full
		} else {
			store = view.detachedSessionFile()
		}
	}
	historyLeaf := store.LeafID
	if request.HistoryLeaf != nil {
		var leaf *string
		if json.Unmarshal(request.HistoryLeaf, &leaf) != nil || leaf == nil || !store.BranchContains(*leaf) {
			return responseFailure(nil, command, "History branch changed", nil)
		}
		historyLeaf = *leaf
	}
	rows := store.TranscriptPage(*page)
	if rows == nil {
		return responseFailure(nil, command, "History branch changed", nil)
	}
	for i, message := range rows.Messages {
		rows.Messages[i] = cloneRaw(message)
	}
	if elide {
		ElideSnapshotImagePayloads(rows.Messages)
	}
	return responseSuccess(nil, command, map[string]any{"messages": rows.Messages, "firstEntryId": rows.FirstEntryID, "lastEntryId": rows.LastEntryID, "more": rows.More, "historyLeafId": historyLeaf})
}

// HandleGetSessionMessages returns a role-filtered transcript slice.
func (w *Worker) HandleGetSessionMessages(payload json.RawMessage) DaemonResponse {
	const command = "get_session_messages"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var request struct {
		Start int64    `json:"start"`
		Limit uint64   `json:"limit"`
		Roles []string `json:"roles"`
	}
	if err := json.Unmarshal(payload, &request); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	query, err := NewSessionMessagesQuery(request.Start, request.Limit, request.Roles)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	snapshot := w.coreSnapshot()
	if snapshot.storeSlot == nil {
		return responseFailure(nil, command, "Session history is unavailable", nil)
	}
	if snapshot.ShutdownRequested {
		return responseFailure(nil, command, "Session is shutting down", nil)
	}
	view := snapshot.storeSlot.Load()
	if view == nil {
		return responseFailure(nil, command, "Session history is unavailable", nil)
	}
	store := view.detachedSessionFile()
	messages := query.Read(store, snapshot.runningToolCalls)
	if messages == nil {
		path := view.Path
		full, err := OpenSessionFile(path)
		if err != nil {
			return responseFailure(nil, command, err.Error(), nil)
		}
		current := w.coreSnapshot()
		if current.storeSlot != snapshot.storeSlot {
			return responseFailure(nil, command, "Session changed while reading history", nil)
		}
		view = current.storeSlot.Load()
		if view == nil || view.Path != path {
			return responseFailure(nil, command, "Session changed while reading history", nil)
		}
		if view.windowed {
			full.mergeWindowTail(view.entries[view.windowLoadedEntries:])
			full.LeafID, full.leafCleared = view.LeafID, !view.HasActiveLeaf
			messages = query.Read(full, current.runningToolCalls)
		} else {
			messages = query.Read(view.detachedSessionFile(), current.runningToolCalls)
		}
	}
	if messages == nil {
		return responseFailure(nil, command, "Session history is unavailable", nil)
	}
	reply, err := messages.IntoReply()
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	return responseSuccess(nil, command, reply)
}

// HandleGetState returns the live session summary used by session-state callers.
func (w *Worker) HandleGetState() DaemonResponse {
	const command = "get_state"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	summary, ok := w.publishedSessionSummary()
	if !ok {
		return responseFailure(nil, command, "Session store snapshot is not available", nil)
	}
	data := struct {
		SessionSummary
		DaybreakBlue bool `json:"daybreakBlue"`
	}{SessionSummary: summary}
	if engine, ok := w.Engine.(interface{ PublishedDaybreakBlue() bool }); ok {
		data.DaybreakBlue = engine.PublishedDaybreakBlue()
	}
	return responseSuccess(nil, command, data)
}

// HandleSetAutoCompaction updates the live worker and engine toggle.
func (w *Worker) HandleSetAutoCompaction(payload json.RawMessage) DaemonResponse {
	const command = "set_auto_compaction"
	if w == nil {
		return responseFailure(nil, command, "Session is still initializing", nil)
	}
	var request struct {
		Enabled bool `json:"enabled"`
	}
	_ = json.Unmarshal(payload, &request)
	loop, release := w.acquireSessionLoop()
	defer release()
	if err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || !session.Created {
			return fmt.Errorf("Session is still initializing")
		}
		if session.Store != nil {
			if _, err := session.Store.PersistEntry("custom", sessionEntryFields(map[string]any{"customType": "auto_compaction_setting", "data": request.Enabled}), NowISO()); err != nil {
				return err
			}
		}
		session.AutoCompactionEnabled = request.Enabled
		return nil
	}); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	if engine, ok := w.Engine.(interface{ SetAutoCompactionEnabled(bool) }); ok {
		engine.SetAutoCompactionEnabled(request.Enabled)
	}
	return responseSuccess(nil, command, nil)
}

// HandleAbortRetry asks the running turn to stop retrying.
func (w *Worker) HandleAbortRetry() DaemonResponse {
	const command = "abort_retry"
	if w == nil {
		return responseFailure(nil, command, "Session is still initializing", nil)
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	if err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || !session.Created {
			return fmt.Errorf("Session is still initializing")
		}
		session.RetryAbortRequested = true
		close(w.stateChanged)
		w.stateChanged = make(chan struct{})
		return nil
	}); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	return responseSuccess(nil, command, nil)
}

// HandleWaitForHeadlessCompletion waits for a quiescent worker and returns autonomous status.
func (w *Worker) HandleWaitForHeadlessCompletion(ctx context.Context) DaemonResponse {
	const command = "wait_for_headless_completion"
	if w == nil {
		return responseFailure(nil, command, "Session is still initializing", nil)
	}
	if !w.coreSnapshot().Created {
		return responseFailure(nil, command, "Session is still initializing", nil)
	}
	if err := w.WaitForIdle(ctx); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	status := core.AgentAutonomousStatus{}
	if engine, ok := w.Engine.(interface {
		AutonomousStatus() core.AgentAutonomousStatus
	}); ok {
		status = engine.AutonomousStatus()
	}
	raw, err := json.Marshal(status)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	data := map[string]any{}
	if err = json.Unmarshal(raw, &data); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	data["outstandingBackgroundJobs"] = uint64(0)
	return responseSuccess(nil, command, data)
}

// HandleMarkAnthropicWarningShown records that the one-time warning was displayed.
func (w *Worker) HandleMarkAnthropicWarningShown() DaemonResponse {
	const command = "mark_anthropic_warning_shown"
	if w == nil {
		return responseFailure(nil, command, "Session is still initializing", nil)
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	if err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || !session.Created || session.Store == nil {
			return fmt.Errorf("Session is still initializing")
		}
		store := session.Store
		if store.AnthropicWarningShown() {
			return nil
		}
		if err := store.MarkAnthropicWarningShown(); err != nil {
			return err
		}
		store.RecordAnthropicWarningShown()
		return nil
	}); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	return responseSuccess(nil, command, nil)
}

// HandleGetSessionContext projects the active branch into the engine context shape.
func (w *Worker) HandleGetSessionContext() DaemonResponse {
	const command = "get_session_context"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	snapshot := w.Snapshot()
	if snapshot.Store == nil {
		return responseFailure(nil, command, "Session is still initializing", nil)
	}
	sessionContext := core.BuildSessionContext(snapshot.Store.BranchFileEntries(), snapshot.Store.ActiveLeafID())
	var model any
	if sessionContext.Model != nil {
		model = map[string]string{"provider": sessionContext.Model[0], "modelId": sessionContext.Model[1]}
	}
	messages := sessionContext.Messages
	if messages == nil {
		messages = []types.AgentMessage{}
	}
	data := map[string]any{"context": map[string]any{"messages": messages, "thinkingLevel": sessionContext.ThinkingLevel, "serviceTier": sessionContext.ServiceTier, "model": model}}
	return responseSuccess(nil, command, data)
}
