package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

// AgentDeliveryInput is the validated wire-level part of an agent delivery.
type AgentDeliveryInput struct {
	Message      string
	Priority     string
	InboxOnly    bool
	DeliveryMode string
	Sender       json.RawMessage
	SenderName   string
}

// ParseAgentDeliveryInput validates fields whose refusal order is part of the wire contract.
func ParseAgentDeliveryInput(payload json.RawMessage, paused, suspended bool) (AgentDeliveryInput, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return AgentDeliveryInput{}, fmt.Errorf("invalid payload: %w", err)
	}
	var result AgentDeliveryInput
	_ = json.Unmarshal(fields["message"], &result.Message)
	normalized, err := core.NormalizeAgentSessionMessage(result.Message)
	if err != nil {
		return result, err
	}
	result.Message = normalized
	if paused {
		return result, fmt.Errorf("Agent messaging is paused")
	}
	if suspended {
		return result, fmt.Errorf("%s", QueuedInputSuspended)
	}
	result.Priority = "default"
	if raw, ok := fields["priority"]; ok {
		if json.Unmarshal(raw, &result.Priority) != nil || (result.Priority != "low" && result.Priority != "default" && result.Priority != "medium" && result.Priority != "high") {
			return result, fmt.Errorf("priority must be \"low\", \"default\", \"medium\", or \"high\"")
		}
	}
	_ = json.Unmarshal(fields["inboxOnly"], &result.InboxOnly)
	if result.InboxOnly && result.Priority != "low" {
		return result, fmt.Errorf("Inbox-only agent messages must use low priority")
	}
	result.DeliveryMode = "steer"
	var mode string
	if json.Unmarshal(fields["deliveryMode"], &mode) == nil && mode == "follow_up" {
		result.DeliveryMode = mode
	}
	result.Sender = append(json.RawMessage(nil), fields["sender"]...)
	if len(result.Sender) == 0 {
		result.Sender = json.RawMessage("null")
	}
	var sender map[string]json.RawMessage
	_ = json.Unmarshal(result.Sender, &sender)
	for _, key := range []string{"sessionName", "sessionId", "activeSessionId", "clientId"} {
		var name string
		if json.Unmarshal(sender[key], &name) == nil {
			result.SenderName = name
			break
		}
	}
	if result.SenderName == "" {
		result.SenderName = "unknown"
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
	case PauseOwnedByAnotherSession:
		return responseFailure(nil, "release_session_input_pause", fmt.Sprintf("Session input pause belongs to another session: %s", pauseID), nil)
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
	w.Mu.Lock()
	admissionID := fields.AdmissionID
	admissionStatus, admitted := w.promptAdmissions.cancel(admissionID)
	_, running := w.Core.RunningAdmissionIDs[admissionID]
	queued := false
	for _, items := range [][]QueuedItem{w.Core.Steering, w.Core.FollowUp} {
		for _, item := range items {
			if item.AdmissionID != nil && *item.AdmissionID == admissionID {
				queued = true
				break
			}
		}
	}
	wasQueued := admitted && (admissionStatus == AdmissionCancelled || (fields.CancelOwned && admissionStatus == AdmissionOwned && queued))
	if wasQueued {
		remove := func(items []QueuedItem) []QueuedItem {
			out := items[:0]
			for _, item := range items {
				if item.AdmissionID != nil && *item.AdmissionID == admissionID {
					continue
				}
				out = append(out, item)
			}
			return out
		}
		w.Core.Steering = remove(w.Core.Steering)
		w.Core.FollowUp = remove(w.Core.FollowUp)
		w.promptAdmissions.clear(admissionID)
	}
	abortRunning := admitted && fields.CancelOwned && admissionStatus == AdmissionOwned && running
	if abortRunning {
		w.Core.AbortRequested, w.Core.TurnCancelled = true, true
	}
	status := "unknown"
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
	}
	w.Mu.Unlock()
	if wasQueued {
		w.checkpointQueueRecovery(QueueCheckpoint{Operation: "queue_dropped"})
		w.notifyInboxWork()
		w.signalStateChanged()
		if err := w.PushRosterDelta(); err != nil {
			log.Printf("unable to push roster delta after prompt admission cancellation: %v", err)
		}
	}
	if abortRunning && w.Engine != nil {
		w.Engine.AbortInFlightTurn()
	}
	return responseSuccess(nil, "cancel_prompt_admission", map[string]string{"status": status})
}

// HandleWorkerDeliverMessage validates a peer delivery and admits it to the inbox or turn queue.
func (w *Worker) HandleWorkerDeliverMessage(payload json.RawMessage) DaemonResponse {
	const command = "worker_deliver_message"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	w.Mu.Lock()
	suspended := w.Core.QueuedInputSuspended && !w.Core.Busy && !w.Core.Compacting
	w.Mu.Unlock()
	delivery, err := ParseAgentDeliveryInput(payload, w.agentMessages.Paused(), suspended)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	lane := LaneSteering
	if delivery.DeliveryMode == "follow_up" {
		lane = LaneFollowUp
	}
	engine, hasEngine := w.Engine.(*AgentSessionEngine)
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
	var senderMap map[string]json.RawMessage
	_ = json.Unmarshal(delivery.Sender, &senderMap)
	var senderActive, senderParentActive, senderParent string
	_ = json.Unmarshal(senderMap["activeSessionId"], &senderActive)
	_ = json.Unmarshal(senderMap["parentActiveSessionId"], &senderParentActive)
	_ = json.Unmarshal(senderMap["parentSessionId"], &senderParent)
	var relationship *core.AgentFamilyRelationship
	w.Mu.Lock()
	if (senderParentActive != "" && senderParentActive == w.Core.ActiveSessionID) || (senderParent != "" && w.Core.Store != nil && senderParent == w.Core.Store.Header.ID) {
		child := core.AgentFamilyChild
		relationship = &child
	}
	queued := w.Core.Busy
	activeSessionID := w.Core.ActiveSessionID
	sessionID := activeSessionID
	if w.Core.Store != nil {
		sessionID = w.Core.Store.Header.ID
	}
	runtimeKind := w.Core.RuntimeKind
	w.Mu.Unlock()
	if senderActive != "" && hasEngine {
		engine.MarkChildReply(senderActive)
	}
	target, _ := json.Marshal(receivingTarget(ReceivingSessionSummary{ActiveSessionID: &activeSessionID, SessionID: sessionID, RuntimeKind: &runtimeKind}))
	id := core.CreateAgentSessionMessageID()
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
	w.Mu.Lock()
	queued = w.Core.Busy
	if err := core.AssertAgentMessageQueueCapacity(pendingAgentMessages(0, w.Core.Steering, w.Core.FollowUp), core.DefaultAgentMessageMaxPendingPerSession); err != nil {
		w.Mu.Unlock()
		return responseFailure(nil, command, err.Error(), nil)
	}
	preview := core.AgentMessageReceivedPreviewLabel + ": " + delivery.Message
	w.Core.Enqueue(lane, QueuedItem{Message: prompt, Priority: PriorityBackground, Preview: &preview, CustomMessage: custom, AgentMessage: &delivery.Message, QueueVisible: true, Policy: TurnInjected})
	w.Mu.Unlock()
	operation := "steer_queued"
	if lane == LaneFollowUp {
		operation = "follow_up_queued"
	}
	w.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: operation})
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
		return failure("Session is not available")
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(payload, &fields) != nil {
		return failure("Invalid prompt payload")
	}
	var message, streaming, admissionID string
	_ = json.Unmarshal(fields["message"], &message)
	_ = json.Unmarshal(fields["streamingBehavior"], &streaming)
	_ = json.Unmarshal(fields["admissionId"], &admissionID)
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
	w.Mu.Lock()
	if !w.Core.Created {
		w.Mu.Unlock()
		return failure("Session is not available")
	}
	if w.Core.QueuedInputSuspended && !w.Core.Busy {
		if _, hasStreaming := fields["streamingBehavior"]; !hasStreaming {
			w.Mu.Unlock()
			return failure(QueuedInputSuspended)
		}
		w.Core.QueuedInputSuspended = false
	}
	busy := w.Core.Busy
	lane := LaneSteering
	if streaming != "steer" && busy {
		lane = LaneFollowUp
	}
	item := QueuedItem{Message: message, Priority: PriorityHuman, CustomMessage: custom, Images: images, Policy: TurnDirect}
	if admissionID != "" {
		if !w.promptAdmissions.commit(admissionID) {
			w.Mu.Unlock()
			return failure("Prompt admission was cancelled.")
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
	var done chan TurnSettle
	if wait {
		done = make(chan TurnSettle, 1)
		item.Done = done
	}
	w.Core.Enqueue(lane, item)
	admissionQueued = admissionID != ""
	close(w.stateChanged)
	w.stateChanged = make(chan struct{})
	w.Mu.Unlock()
	operation := "steer_queued"
	if lane == LaneFollowUp {
		operation = "follow_up_queued"
	}
	w.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: operation})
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
	if w == nil || w.Core == nil {
		return failure("Session is not available")
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(payload, &fields) != nil {
		return failure("Invalid queue payload")
	}
	var message string
	_ = json.Unmarshal(fields["message"], &message)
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
	images := parsePromptImages(payload)
	w.Mu.Lock()
	if !w.Core.Created {
		w.Mu.Unlock()
		return failure("Session is not available")
	}
	w.Core.QueuedInputSuspended = false
	item := QueuedItem{Message: message, Priority: PriorityHuman, CustomMessage: custom, Images: images, QueueVisible: true, Policy: TurnQueued}
	if custom != nil {
		item.Priority = PriorityBackground
	}
	w.Core.Enqueue(lane, item)
	close(w.stateChanged)
	w.stateChanged = make(chan struct{})
	w.Mu.Unlock()
	w.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: command + "_queued"})
	select {
	case w.Work <- struct{}{}:
	default:
	}
	return responseSuccess(nil, command, map[string]any{"queued": true})
}

// HandleAbort cancels the active turn and parks queue-visible inputs.
func (w *Worker) HandleAbort() DaemonResponse {
	w.requestAbort(false)
	return responseSuccess(nil, "abort", nil)
}

// HandleAbortAndSendQueued resumes preserved queue-visible work after aborting the active turn.
func (w *Worker) HandleAbortAndSendQueued() DaemonResponse {
	w.requestAbort(true)
	return responseSuccess(nil, "abort_and_send_queued", nil)
}

func (w *Worker) requestAbort(sendQueued bool) {
	if w == nil || w.Core == nil {
		return
	}
	w.Mu.Lock()
	core := w.Core
	core.AbortRequested = true
	core.TurnCancelled = true
	core.QueuedInputSuspended = true
	cancel := w.turnCancel
	cancelInvisible := func(lane []QueuedItem) []QueuedItem {
		kept := make([]QueuedItem, 0, len(lane))
		for _, item := range lane {
			if item.QueueVisible {
				kept = append(kept, item)
			} else if item.Done != nil {
				select {
				case item.Done <- TurnSettle{Kind: TurnWithdrawn, Text: PromptAbortedBeforeDelivery}:
				default:
				}
			}
		}
		return kept
	}
	core.Steering = cancelInvisible(core.Steering)
	core.FollowUp = cancelInvisible(core.FollowUp)
	if sendQueued {
		armed := false
		for i := range core.Steering {
			item := &core.Steering[i]
			if item.QueueVisible && item.AgentMessage == nil && len(item.CustomMessage) == 0 {
				item.ForcedBatch = true
				armed = true
			}
		}
		if armed {
			core.ForcedAllSteering = true
		}
	}
	resume := sendQueued && !core.ShutdownRequested && (len(core.Steering) > 0 || len(core.FollowUp) > 0)
	if resume {
		core.QueuedInputSuspended = false
	}
	close(w.stateChanged)
	w.stateChanged = make(chan struct{})
	w.Mu.Unlock()
	w.clearWithdrawnProgressNote()
	w.checkpointQueueRecovery(QueueCheckpoint{Operation: "queue_purged"})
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
}

// HandleClearQueue removes pending inputs and settles their synchronous waiters.
func (w *Worker) HandleClearQueue() DaemonResponse {
	const command = "clear_queue"
	fail := func(text string) DaemonResponse { return responseFailure(nil, command, text, nil) }
	if w == nil || w.Core == nil {
		return fail("Session is not available")
	}
	w.Mu.Lock()
	if !w.Core.Created {
		w.Mu.Unlock()
		return fail("Session is not available")
	}
	drain := func(lane []QueuedItem) ([]QueuedItem, []string) {
		messages := make([]string, 0, len(lane))
		for _, item := range lane {
			messages = append(messages, item.Message)
			if item.Done != nil {
				select {
				case item.Done <- TurnSettle{Kind: TurnWithdrawn, Text: QueuedPromptDeleted}:
				default:
				}
			}
		}
		return nil, messages
	}
	steering, steeringText := drain(w.Core.Steering)
	follow, followText := drain(w.Core.FollowUp)
	w.Core.Steering = steering
	w.Core.FollowUp = follow
	w.Core.ForcedAllSteering = false
	close(w.stateChanged)
	w.stateChanged = make(chan struct{})
	w.Mu.Unlock()
	w.clearWithdrawnProgressNote()
	w.checkpointQueueRecovery(QueueCheckpoint{Operation: "queue_purged"})
	w.notifyInboxWork()
	data := map[string]any{"steering": steeringText, "followUp": followText}
	return responseSuccess(nil, command, data)
}

// HandleAbortAndClearQueue withdraws queued input and cancels the active turn.
func (w *Worker) HandleAbortAndClearQueue() DaemonResponse {
	cleared := w.HandleClearQueue()
	if !cleared.Success {
		return cleared
	}
	w.requestAbort(false)
	return responseSuccess(nil, "abort_and_clear_queue", cleared.Data)
}

// HandleGetQueue reports the current human-readable queue previews.
func (w *Worker) HandleGetQueue() DaemonResponse {
	const command = "get_queue"
	fail := func(text string) DaemonResponse { return responseFailure(nil, command, text, nil) }
	if err := w.requireCreated(command); err != nil {
		return fail(err.Error())
	}
	w.Mu.Lock()
	defer w.Mu.Unlock()
	project := func(items []QueuedItem) []string {
		out := make([]string, 0, len(items))
		for _, item := range items {
			if item.Preview != nil {
				out = append(out, *item.Preview)
			} else {
				out = append(out, item.Message)
			}
		}
		return out
	}
	return responseSuccess(nil, command, map[string]any{"steering": project(w.Core.Steering), "followUp": project(w.Core.FollowUp)})
}

// HandleResumeQueue releases the parked input lanes and wakes the turn pump.
func (w *Worker) HandleResumeQueue() DaemonResponse {
	const command = "resume_queue"
	fail := func(text string) DaemonResponse { return responseFailure(nil, command, text, nil) }
	if w == nil || w.Core == nil {
		return fail("Session is not available")
	}
	w.Mu.Lock()
	if !w.Core.Created {
		w.Mu.Unlock()
		return fail("Session is not available")
	}
	hasWork := len(w.Core.Steering) > 0 || len(w.Core.FollowUp) > 0
	w.Core.QueuedInputSuspended = false
	w.Core.AbortRequested = false
	w.Core.TurnCancelled = false
	close(w.stateChanged)
	w.stateChanged = make(chan struct{})
	w.Mu.Unlock()
	if hasWork {
		select {
		case w.Work <- struct{}{}:
		default:
		}
	}
	return responseSuccess(nil, command, nil)
}

// HandleSetQueueMode updates live queue delivery and persists the selected mode.
func (w *Worker) HandleSetQueueMode(command string, payload json.RawMessage) DaemonResponse {
	fail := func(text string) DaemonResponse { return responseFailure(nil, command, text, nil) }
	if w == nil || w.Core == nil || (command != "set_steering_mode" && command != "set_follow_up_mode") {
		return fail("Session is not available")
	}
	var request struct {
		Mode string `json:"mode"`
	}
	if json.Unmarshal(payload, &request) != nil || (request.Mode != "all" && request.Mode != "one-at-a-time") {
		return fail(command + " requires mode \"all\" or \"one-at-a-time\"")
	}
	w.Mu.Lock()
	if !w.Core.Created {
		w.Mu.Unlock()
		return fail("Session is not available")
	}
	if command == "set_steering_mode" {
		w.Core.SteeringMode = request.Mode
	} else {
		w.Core.FollowUpMode = request.Mode
	}
	steering, followUp, cwd := w.Core.SteeringMode, w.Core.FollowUpMode, w.Core.CWD
	w.Mu.Unlock()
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
func (w *Worker) HandleShutdown(ctx context.Context, payload json.RawMessage) DaemonResponse {
	const command = "shutdown"
	fail := func(text string) DaemonResponse { return responseFailure(nil, command, text, nil) }
	if w == nil || w.Core == nil {
		return fail("Session is not available")
	}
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
	w.Mu.Lock()
	core := w.Core
	interrupted := core.Busy && !core.AbortRequested && !core.TurnCompleted
	core.ShutdownRequested = true
	core.QueuedInputSuspended = true
	core.AbortRequested = true
	cancel := w.turnCancel
	close(w.stateChanged)
	w.stateChanged = make(chan struct{})
	w.Mu.Unlock()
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
	if engine, ok := w.Engine.(*AgentSessionEngine); ok {
		engine.AbortAutoCompaction()
	}
	if w.Engine != nil {
		w.Engine.AbortInFlightTurn()
	}
	select {
	case w.Work <- struct{}{}:
	default:
	}
	if err := w.WaitForIdle(ctx); err != nil {
		return fail(err.Error())
	}
	if request.DaemonShutdown && interrupted {
		w.Mu.Lock()
		if !w.Core.TurnCancelled && !w.Core.TurnCompleted {
			w.Core.Steering = append([]QueuedItem{{Message: restartContinuationPrompt, Priority: PriorityHuman, Policy: TurnDirect}}, w.Core.Steering...)
		}
		w.Mu.Unlock()
	}
	if engine, ok := w.Engine.(*AgentSessionEngine); ok {
		if err := engine.DisposeKernel(ctx); err != nil {
			slogDaemonError("dispose worker kernel during shutdown", err)
		}
		engine.EndTelemetry()
	}
	if w.sessionLease != nil {
		w.sessionLease.Release()
		w.sessionLease = nil
	}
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
	if w.Config.RecoveryJournalPath != "" {
		w.recoveryMu.Lock()
		journal, err := w.recoveryJournalLocked()
		ephemeral := !w.recoveryJournalReady && journal != nil
		if err == nil && journal != nil {
			err = journal.RecordQueueSnapshot(core.ActiveSessionID, queueLaneRecords(core.Steering), queueLaneRecords(core.FollowUp), core.QueuedInputSuspended)
		}
		if ephemeral {
			closeErr := journal.Close()
			w.recoveryJournal = nil
			if err == nil {
				err = closeErr
			}
		}
		w.recoveryMu.Unlock()
		if err != nil {
			return responseFailure(nil, command, err.Error(), nil)
		}
	}
	messages := func(items []QueuedItem) []string {
		out := make([]string, 0, len(items))
		for _, item := range items {
			out = append(out, item.Message)
		}
		return out
	}
	data := map[string]any{"activeSessionId": core.ActiveSessionID, "sessionId": sessionID, "sessionFile": sessionFile, "cwd": core.CWD, "generation": core.Generation, "runtimeMetadata": map[string]any{"kind": core.RuntimeKind, "rlmChildId": core.RLMChildID, "parentSessionId": core.ParentSessionID, "rlmDepth": core.RLMDepth}, "queue": map[string]any{"actions": core.LastActionSnapshot, "steering": messages(core.Steering), "followUps": messages(core.FollowUp)}, "busy": core.Busy, "compacting": core.Compacting}
	return responseSuccess(nil, command, data)
}

const sessionRenamedCustomType = "session_renamed"

// HandleRename persists the session name and announces the change to listeners.
func (w *Worker) HandleRename(command string, payload json.RawMessage) DaemonResponse {
	fail := func(text string) DaemonResponse { return responseFailure(nil, command, text, nil) }
	if w == nil || w.Core == nil {
		return fail("Session is not available")
	}
	var request struct {
		Name      string `json:"name"`
		RenamedBy string `json:"renamedBy"`
	}
	if json.Unmarshal(payload, &request) != nil {
		return fail("Invalid session name")
	}
	if strings.TrimSpace(request.Name) == "" {
		return fail("Session name cannot be empty")
	}
	w.Mu.Lock()
	if !w.Core.Created || w.Core.Store == nil {
		w.Mu.Unlock()
		return fail("Session is not available")
	}
	store := w.Core.Store
	var previous string
	for i := len(store.Entries) - 1; i >= 0; i-- {
		entry := store.Entries[i]
		if entry.Type == "session_info" {
			if raw, ok := entry.Fields["name"]; ok {
				_ = json.Unmarshal(raw, &previous)
				break
			}
		}
	}
	nameRaw, _ := json.Marshal(request.Name)
	if _, err := store.PersistEntry("session_info", map[string]json.RawMessage{"name": nameRaw}, NowISO()); err != nil {
		w.Mu.Unlock()
		return fail(err.Error())
	}
	if previous != "" && previous != request.Name {
		content := fmt.Sprintf("Session renamed `%s` -> `%s`", previous, request.Name)
		if request.RenamedBy == "parent" {
			content += " by parent"
		}
		customType, _ := json.Marshal(sessionRenamedCustomType)
		data, _ := json.Marshal(map[string]any{"content": content, "display": true})
		if _, err := store.PersistEntry("custom", map[string]json.RawMessage{"customType": customType, "data": data}, NowISO()); err != nil {
			w.Mu.Unlock()
			return fail(err.Error())
		}
	}
	w.Mu.Unlock()
	event, _ := json.Marshal(map[string]any{"type": "session_info_changed", "name": request.Name})
	w.Events.Send(SessionEventFrame(event))
	return responseSuccess(nil, command, map[string]any{"name": request.Name})
}

// HandleGetLastAssistantText returns the newest non-empty assistant message text.
func (w *Worker) HandleGetLastAssistantText() DaemonResponse {
	const command = "get_last_assistant_text"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	core := w.Snapshot()
	if core.Store == nil {
		return responseFailure(nil, command, "Session is not available", nil)
	}
	var text any
	messages := core.Store.Messages()
	for i := len(messages) - 1; i >= 0; i-- {
		var message map[string]json.RawMessage
		if json.Unmarshal(messages[i], &message) != nil {
			continue
		}
		var role string
		if json.Unmarshal(message["role"], &role) != nil || role != "assistant" {
			continue
		}
		value := messageText(messages[i])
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
	core := w.Snapshot()
	if core.Store == nil {
		return responseFailure(nil, command, "Session is still initializing", nil)
	}
	header, err := SessionHeaderLine(core.Store.Header)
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
	core := w.Snapshot()
	if core.Store == nil {
		return responseFailure(nil, command, "Session is still initializing", nil)
	}
	var window *uint64
	if engine, ok := w.Engine.(interface{ ModelContextWindow() *uint64 }); ok {
		window = engine.ModelContextWindow()
	}
	return responseSuccess(nil, command, SessionStats(core.Store, window))
}

// HandleGetMessages returns the persisted transcript or a bounded branch page.
func (w *Worker) HandleGetMessages(payload json.RawMessage) DaemonResponse {
	const command = "get_messages"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	core := w.Snapshot()
	if core.Store == nil {
		return responseFailure(nil, command, "History branch changed", nil)
	}
	page := transcriptPage(payload)
	if page == nil {
		return responseSuccess(nil, command, map[string]any{"messages": core.Store.Messages()})
	}
	historyLeaf := core.Store.LeafID
	var request map[string]json.RawMessage
	_ = json.Unmarshal(payload, &request)
	if raw, ok := request["historyLeafId"]; ok {
		if json.Unmarshal(raw, &historyLeaf) != nil || !core.Store.BranchContains(historyLeaf) {
			return responseFailure(nil, command, "History branch changed", nil)
		}
	}
	rows := core.Store.TranscriptPage(*page)
	if rows == nil {
		return responseFailure(nil, command, "History branch changed", nil)
	}
	return responseSuccess(nil, command, map[string]any{"messages": rows.Messages, "firstEntryId": rows.FirstEntryID, "lastEntryId": rows.LastEntryID, "more": rows.More, "historyLeafId": historyLeaf})
}

// HandleGetSessionMessages returns a role-filtered transcript slice.
func (w *Worker) HandleGetSessionMessages(payload json.RawMessage) DaemonResponse {
	const command = "get_session_messages"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	core := w.Snapshot()
	if core.Store == nil {
		return responseFailure(nil, command, "Session history is unavailable", nil)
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
	messages := query.Read(core.Store, core.RunningToolCalls)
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
	if w == nil || w.Core == nil {
		return responseFailure(nil, command, "Session is not available", nil)
	}
	core := w.Snapshot()
	if !core.Created {
		return responseFailure(nil, command, "Session is not available", nil)
	}
	var sessionID, sessionFile, created, modified, firstMessage, sessionName any
	messageCount := 0
	if core.Store != nil {
		sessionID = core.Store.Header.ID
		created = core.Store.Header.Timestamp
		messageCount = len(core.Store.Messages())
		if core.Store.Path != "" {
			sessionFile = core.Store.Path
			if info, err := os.Stat(core.Store.Path); err == nil {
				modified = info.ModTime().UTC().Format(time.RFC3339Nano)
			}
		}
		if view, ok := core.Store.windowView(); ok {
			messageCount = view.MessageCount
			firstMessage = view.FirstMessage
			if view.Name != nil {
				sessionName = *view.Name
			}
		} else if messages := core.Store.Messages(); len(messages) > 0 {
			firstMessage = messageText(messages[0])
		}
	}
	lifecycle, activity, active := projectSummaryStatus(summaryProjection{Busy: core.Busy, Compacting: core.Compacting, HasQueued: len(core.Steering)+len(core.FollowUp) > 0, MessageCount: messageCount, RuntimeKind: core.RuntimeKind})
	data := map[string]any{"id": core.ActiveSessionID, "activeSessionId": core.ActiveSessionID, "sessionId": sessionID, "sessionFile": sessionFile, "sessionName": sessionName, "cwd": core.CWD, "runtimeKind": core.RuntimeKind, "lifecycle": lifecycle, "activity": activity, "isSessionActive": active, "isStreaming": core.Busy, "isCompacting": core.Compacting, "isRunningTools": core.Busy && len(core.RunningToolCalls) > 0, "hasRunningSubagents": false, "attachedClients": len(core.AttachedClientIDs), "messageCount": messageCount, "sessionActions": sessionSnapshot(&core), "created": created, "modified": modified, "firstMessage": firstMessage, "toolUseCount": core.ToolUseCount, "daybreakBlue": false}
	return responseSuccess(nil, command, data)
}

// HandleSetAutoCompaction updates the live worker and engine toggle.
func (w *Worker) HandleSetAutoCompaction(payload json.RawMessage) DaemonResponse {
	const command = "set_auto_compaction"
	if w == nil || w.Core == nil {
		return responseFailure(nil, command, "Session is not available", nil)
	}
	var request struct {
		Enabled bool `json:"enabled"`
	}
	_ = json.Unmarshal(payload, &request)
	w.Mu.Lock()
	if !w.Core.Created {
		w.Mu.Unlock()
		return responseFailure(nil, command, "Session is not available", nil)
	}
	w.Core.AutoCompactionEnabled = request.Enabled
	w.Mu.Unlock()
	if engine, ok := w.Engine.(interface{ SetAutoCompactionEnabled(bool) }); ok {
		engine.SetAutoCompactionEnabled(request.Enabled)
	}
	return responseSuccess(nil, command, nil)
}

// HandleAbortRetry asks the running turn to stop retrying.
func (w *Worker) HandleAbortRetry() DaemonResponse {
	const command = "abort_retry"
	if w == nil || w.Core == nil {
		return responseFailure(nil, command, "Session is not available", nil)
	}
	w.Mu.Lock()
	if !w.Core.Created {
		w.Mu.Unlock()
		return responseFailure(nil, command, "Session is not available", nil)
	}
	w.Core.RetryAbortRequested = true
	close(w.stateChanged)
	w.stateChanged = make(chan struct{})
	w.Mu.Unlock()
	return responseSuccess(nil, command, nil)
}

// HandleWaitForHeadlessCompletion waits for a quiescent worker and returns autonomous status.
func (w *Worker) HandleWaitForHeadlessCompletion(ctx context.Context) DaemonResponse {
	const command = "wait_for_headless_completion"
	if w == nil || w.Core == nil {
		return responseFailure(nil, command, "Session is not available", nil)
	}
	w.Mu.Lock()
	created := w.Core.Created
	w.Mu.Unlock()
	if !created {
		return responseFailure(nil, command, "Session is not available", nil)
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
	if w == nil || w.Core == nil {
		return responseFailure(nil, command, "Session is not available", nil)
	}
	w.Mu.Lock()
	defer w.Mu.Unlock()
	if !w.Core.Created {
		return responseFailure(nil, command, "Session is not available", nil)
	}
	store := w.Core.Store
	if store == nil {
		return responseFailure(nil, command, "Session is still initializing", nil)
	}
	if store.AnthropicWarningShown() {
		return responseSuccess(nil, command, nil)
	}
	if err := store.MarkAnthropicWarningShown(); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	store.RecordAnthropicWarningShown()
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
	data := map[string]any{"context": map[string]any{"messages": sessionContext.Messages, "thinkingLevel": sessionContext.ThinkingLevel, "serviceTier": sessionContext.ServiceTier, "model": model}}
	return responseSuccess(nil, command, data)
}
