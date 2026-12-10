package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

const sessionActionRecoveryFormatVersion = 1
const (
	inboxArrivalQueueKey  = "inbox:arrival"
	inboxReminderQueueKey = "inbox:reminder"
)

// buildCustomMessageRow validates the wire CustomMessage shape and creates its durable row.
// Missing display defaults to true, while absent or null details are omitted.
func buildCustomMessageRow(message any, nowMS int64) (map[string]any, bool) {
	fields, ok := message.(map[string]any)
	if !ok {
		return nil, false
	}
	customType, ok := fields["customType"].(string)
	if !ok {
		return nil, false
	}
	content := fields["content"]
	switch content.(type) {
	case string, []any:
	default:
		return nil, false
	}
	display, ok := fields["display"].(bool)
	if !ok {
		display = true
	}
	row := map[string]any{
		"role": "custom", "customType": customType, "content": content,
		"display": display, "timestamp": nowMS,
	}
	if details, exists := fields["details"]; exists && details != nil {
		row["details"] = details
	}
	return row, true
}

func isReservedSessionCustomRow(row map[string]any) bool {
	if IsReservedChildStatusCustomType(row) {
		return true
	}
	kind, _ := row["customType"].(string)
	return kind == "inbox_notice"
}

func sessionCustomIntakeError(row map[string]any) string {
	if !isReservedSessionCustomRow(row) {
		return ""
	}
	if IsReservedChildStatusCustomType(row) {
		return ReservedIntakeError()
	}
	return "Invalid customMessage: the inbox_notice custom type is reserved for daemon-authored agent-inbox notices"
}

// parseAppendCustomMessage validates and builds the durable custom row before any
// caller appends or broadcasts it.
func parseAppendCustomMessage(payload map[string]any, nowMS int64) (map[string]any, error) {
	row, ok := buildCustomMessageRow(payload["message"], nowMS)
	if !ok {
		return nil, fmt.Errorf("append_custom_message requires a custom message")
	}
	if err := sessionCustomIntakeError(row); err != "" {
		return nil, fmt.Errorf("%s", err)
	}
	return row, nil
}

// parseRestoreNextTurn validates the complete input before a caller parks any rows.
func parseRestoreNextTurn(payload map[string]any, nowMS int64) ([]map[string]any, error) {
	messages, ok := payload["messages"].([]any)
	if !ok {
		return nil, fmt.Errorf("restore_next_turn requires a messages array")
	}
	rows := make([]map[string]any, 0, len(messages))
	for _, message := range messages {
		row, ok := buildCustomMessageRow(message, nowMS)
		if !ok {
			return nil, fmt.Errorf("restore_next_turn requires custom messages")
		}
		if err := sessionCustomIntakeError(row); err != "" {
			return nil, fmt.Errorf("%s", err)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// parseRestoreActionsPayload performs the command-level snapshot shape checks.
func parseRestoreActionsPayload(payload map[string]any) ([]RestoredSessionAction, error) {
	snapshot, ok := payload["snapshot"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("restore_actions requires a snapshot")
	}
	return restoreSessionActions(snapshot)
}

type sessionRefineOptions struct {
	Group        bool
	Instructions *string
	RollbackID   *string
	Global       bool
}

// parseSessionRefineOptions mirrors the optional refine command fields. Group/global
// are independent scopes, and absent booleans default false.
func parseSessionRefineOptions(payload map[string]any) sessionRefineOptions {
	options := sessionRefineOptions{}
	options.Group, _ = payload["group"].(bool)
	options.Global, _ = payload["global"].(bool)
	if value, ok := payload["instructions"].(string); ok {
		options.Instructions = &value
	}
	if value, ok := payload["rollbackId"].(string); ok {
		options.RollbackID = &value
	}
	return options
}

// HandleAppendCustomMessage validates, persists, and broadcasts a caller-supplied custom row.

func (w *Worker) emitCustomRow(row map[string]any) error {
	snapshot := w.coreSnapshot()
	if snapshot == nil {
		return fmt.Errorf("session core is unavailable")
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || session.Generation != snapshot.Generation {
			return errEngineSessionReplaced
		}
		w.emitCustomRowLocked(row)
		return nil
	})
	if err != nil {
		slogDaemonError("emit custom row", err)
	}
	return err
}

func (w *Worker) emitCustomRowLocked(row map[string]any) {
	if w.Core == nil {
		return
	}
	if store := w.Core.Store; store != nil {
		fields := make(map[string]json.RawMessage, 4)
		for _, key := range []string{"customType", "content", "display", "details"} {
			value, _ := json.Marshal(row[key])
			fields[key] = value
		}
		_, _ = store.PersistEntry("custom_message", fields, NowISO())
	}
	for _, eventType := range []string{"message_start", "message_end"} {
		event, err := json.Marshal(map[string]any{"type": eventType, "message": row})
		if err != nil {
			continue
		}
		if err := w.enqueueSessionEventLocked(w.Core, event); err != nil {
			slogDaemonError("enqueue custom message event", err)
		}
	}
}
func (w *Worker) HandleAppendCustomMessage(payload map[string]any) map[string]any {
	const command = "append_custom_message"
	if err := w.requireCreated(command); err != nil {
		return map[string]any{"success": false, "error": err.Error()}
	}
	row, err := parseAppendCustomMessage(payload, currentUnixMillis())
	if err != nil {
		return map[string]any{"success": false, "error": err.Error()}
	}
	if err := w.emitCustomRow(row); err != nil {
		return map[string]any{"success": false, "error": err.Error()}
	}
	return map[string]any{"success": true}
}

// HandleRestoreNextTurn validates the full batch before parking any rows. The pending
// rows are replayed by the next accepted turn in their submitted order.
func (w *Worker) HandleRestoreNextTurn(payload map[string]any) map[string]any {
	const command = "restore_next_turn"
	if err := w.requireCreated(command); err != nil {
		return map[string]any{"success": false, "error": err.Error()}
	}
	messages, err := parseRestoreNextTurn(payload, currentUnixMillis())
	if err != nil {
		return map[string]any{"success": false, "error": err.Error()}
	}
	rows := make([]parkedTurnRow, 0, len(messages))
	inputs := make([]*core.Input, 0, len(messages))
	for _, message := range messages {
		row := rawJSON(message)
		rows = append(rows, parkedTurnRow{Row: row})
		inputs = append(inputs, &core.Input{Kind: "parked", Message: row})
	}
	generation := w.replacementGeneration.Load()
	w.recoveryMu.Lock()
	if err := w.checkEngineAdmissionGeneration(generation); err != nil {
		w.recoveryMu.Unlock()
		return map[string]any{"success": false, "error": err.Error()}
	}
	loop, release := w.acquireSessionLoop()
	err = loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return fmt.Errorf("session core is unavailable")
		}
		if err := w.checkEngineAdmissionGeneration(generation); err != nil {
			return err
		}
		if w.mailbox != nil {
			if err := w.mailbox.AcceptBatch(inputs); err != nil {
				return err
			}
			for i := range rows {
				rows[i].InputID = inputs[i].ID
			}
		}
		session.PendingNextTurn = append(session.PendingNextTurn, rows...)
		return nil
	})
	release()
	w.recoveryMu.Unlock()
	if err != nil {
		return map[string]any{"success": false, "error": "Could not persist parked messages: " + err.Error()}
	}
	return map[string]any{"success": true}
}

// HandleRestoreActions admits a crash-recovery snapshot only after every action has
// passed validation. Steering and follow-up lanes remain distinct; successful nonempty
// restores checkpoint and wake the worker exactly once.
func (w *Worker) HandleRestoreActions(payload map[string]any) map[string]any {
	const command = "restore_actions"
	if err := w.requireCreated(command); err != nil {
		return map[string]any{"success": false, "error": err.Error()}
	}
	actions, err := parseRestoreActionsPayload(payload)
	if err != nil {
		return map[string]any{"success": false, "error": err.Error()}
	}
	generation := w.replacementGeneration.Load()
	w.recoveryMu.Lock()
	if err := w.checkEngineAdmissionGeneration(generation); err != nil {
		w.recoveryMu.Unlock()
		return map[string]any{"success": false, "error": err.Error()}
	}
	loop, release := w.acquireSessionLoop()
	restored := 0
	err = loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return fmt.Errorf("session core is unavailable")
		}
		if err := w.checkEngineAdmissionGeneration(generation); err != nil {
			return err
		}
		steering := append([]QueuedItem(nil), session.steeringItems()...)
		followUp := append([]QueuedItem(nil), session.followUpItems()...)
		inputs := make([]*core.Input, 0, len(actions))
		for _, action := range actions {
			item := action.Item
			item.Images = action.Images
			if w.mailbox != nil && w.mailbox.Has(item.InputID) {
				continue
			}
			lane := LaneSteering
			if action.FollowUp {
				lane = LaneFollowUp
			}
			if w.mailbox != nil {
				data, err := json.Marshal(queueLaneRecords([]QueuedItem{item})[0])
				if err != nil {
					return err
				}
				inputs = append(inputs, &core.Input{ID: item.InputID, Kind: "queue", Lane: lane.String(), Message: data})
			}
			if action.FollowUp {
				followUp = append(followUp, item)
			} else {
				steering = append(steering, item)
			}
			restored++
		}
		if restored > 0 && w.recoveryJournal != nil {
			busy := session.Busy || len(steering) != 0 || len(followUp) != 0
			if err := w.recordInboxQueue(w.recoveryJournal, "actions_restored", busy, steering, followUp); err != nil {
				return err
			}
		}
		if w.mailbox != nil {
			if err := w.mailbox.AcceptBatch(inputs); err != nil {
				return err
			}
		}
		session.setQueues(steering, followUp)
		return nil
	})
	release()
	w.recoveryMu.Unlock()
	if err != nil {
		return map[string]any{"success": false, "error": "Could not persist restored actions: " + err.Error()}
	}
	if restored > 0 {
		select {
		case w.Work <- struct{}{}:
		default:
		}
	}
	return map[string]any{"success": true, "data": map[string]any{"restored": len(actions)}}
}

// RestoredSessionAction is the validated action plus its queue placement. Parsing is
// deliberately separate from mutation so callers can validate an entire snapshot first.
type RestoredSessionAction struct {
	Item     QueuedItem
	Images   []PromptImage
	FollowUp bool
}

// restoreSessionActions validates a recovery snapshot and translates turn actions into
// queue items. It returns no partial results on failure.
func restoreSessionActions(snapshot map[string]any) ([]RestoredSessionAction, error) {
	version, ok := integerValue(snapshot["formatVersion"])
	if !ok {
		version = 0
	}
	if version != sessionActionRecoveryFormatVersion {
		return nil, fmt.Errorf("Unsupported session action recovery format version: %d", version)
	}
	actions, ok := snapshot["actions"].([]any)
	if !ok {
		return nil, fmt.Errorf("restore_actions requires a snapshot actions array")
	}
	seen := make(map[string]struct{}, len(actions))
	out := make([]RestoredSessionAction, 0, len(actions))
	for _, raw := range actions {
		action, _ := raw.(map[string]any)
		id, ok := action["id"].(string)
		if !ok {
			return nil, fmt.Errorf("restore_actions requires an action id")
		}
		if _, duplicate := seen[id]; duplicate {
			return nil, fmt.Errorf("Duplicate session action id: %s", id)
		}
		seen[id] = struct{}{}
		payload, _ := action["payload"].(map[string]any)
		if payload == nil {
			payload = map[string]any{}
		}
		kind, _ := payload["kind"].(string)
		if kind == "turn" {
			records, _ := payload["records"].([]any)
			for _, entry := range records {
				record, _ := entry.(map[string]any)
				owner, _ := record["ownerActionId"].(string)
				if owner != id {
					return nil, fmt.Errorf("Session action %s has invalid delivery correlation", id)
				}
			}
		}
		if custom, ok := payload["customMessage"].(map[string]any); ok {
			if err := sessionCustomIntakeError(custom); err != "" {
				return nil, fmt.Errorf("%s (action %s)", err, id)
			}
		}
		queueKey, _ := action["queueKey"].(string)
		if queueKey == inboxArrivalQueueKey || queueKey == inboxReminderQueueKey {
			return nil, fmt.Errorf("Invalid queueKey: the inbox:arrival and inbox:reminder queue keys are reserved for daemon-authored agent-inbox notices (action %s)", id)
		}
		restored := restoredActionToQueueItem(action, payload)
		restored.Item.InputID = "restore:" + id
		out = append(out, restored)
	}
	return out, nil
}

func restoredActionToQueueItem(action, payload map[string]any) RestoredSessionAction {
	priority := PriorityHuman
	if priorityName, ok := action["priority"].(string); ok {
		switch priorityName {
		case "pinned":
			priority = PriorityPinned
		case "user":
			priority = PriorityHuman
		default:
			priority = PriorityBackground
		}
	} else {
		custom := payload["customMessage"] != nil
		agentID, _ := action["agentMessageId"].(string)
		source, _ := action["source"].(string)
		if custom || strings.HasPrefix(agentID, "agentmsg_") || (source != "interactive" && source != "rpc") {
			priority = PriorityBackground
		}
	}
	message, _ := payload["text"].(string)
	item := QueuedItem{Priority: priority, Message: message, QueueVisible: true, Policy: restoredTurnPolicy(rawJSON(payload))}
	if preview, ok := payload["preview"].(string); ok && preview != "" {
		item.Preview = &preview
	}
	if custom, ok := payload["customMessage"]; ok && custom != nil {
		item.CustomMessage = rawJSON(custom)
	}
	if key, ok := action["queueKey"].(string); ok {
		item.QueueKey = &key
	}
	if visible, ok := payload["queueVisible"].(bool); ok {
		item.QueueVisible = visible
	}
	delivery, _ := action["delivery"].(string)
	images := parsePromptImages(rawJSON(payload))
	return RestoredSessionAction{Item: item, Images: images, FollowUp: delivery != "next_turn_boundary"}
}

// HandleRefine executes the user-requested harness refinement, emits durable outcome
// and model-facing notice rows for the captured session generation, then returns the
// typed result. RunRefinement and the generation-scoped emitters are the expected worker
// hooks corresponding to the Rust session engine and event pump.
func (w *Worker) refinementOrigin() *RefinementOrigin {
	snapshot := w.coreSnapshot()
	if snapshot == nil {
		return nil
	}
	store := snapshot.storeSnapshot()
	if store == nil {
		return nil
	}
	return &RefinementOrigin{SessionID: store.SessionID, Generation: snapshot.Generation}
}

func (w *Worker) emitRefinementRowForGeneration(origin *RefinementOrigin, row map[string]any) {
	if origin == nil {
		return
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	if err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session != nil && session.Store != nil && session.Store.SessionID() == origin.SessionID && session.Generation == origin.Generation {
			w.emitCustomRowLocked(row)
		}
		return nil
	}); err != nil {
		slogDaemonError("emit refinement row", err)
	}
}

func (w *Worker) emitRefinementEventForGeneration(origin *RefinementOrigin, event map[string]any) {
	if origin == nil {
		return
	}
	frame, err := json.Marshal(event)
	if err != nil {
		slogDaemonError("marshal refinement event", err)
		return
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	if err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || session.Store == nil || session.Store.SessionID() != origin.SessionID || session.Generation != origin.Generation || w.Events == nil {
			return nil
		}
		return w.enqueueSessionEventLocked(session, frame)
	}); err != nil {
		slogDaemonError("enqueue refinement event", err)
	}
}

func (w *Worker) HandleRefine(payload map[string]any) map[string]any {
	const command = "refine"
	if err := w.requireCreated(command); err != nil {
		return map[string]any{"success": false, "error": err.Error()}
	}
	parsed := parseSessionRefineOptions(payload)
	options := core.RefineOptions{
		Group: parsed.Group, Global: parsed.Global,
		Instructions: parsed.Instructions, RollbackID: parsed.RollbackID,
	}
	runner, ok := w.Engine.(interface {
		RunRefinement(core.RefineOptions) (core.RefinementResult, error)
	})
	if !ok {
		return map[string]any{"success": false, "error": "session refinement is unavailable"}
	}
	origin := w.refinementOrigin()
	result, err := runner.RunRefinement(options)
	if err != nil {
		if origin != nil {
			w.emitRefinementEventForGeneration(origin, map[string]any{
				"type": "refine_failed", "error": err.Error(),
			})
		}
		return map[string]any{"success": false, "error": err.Error()}
	}
	if origin != nil {
		w.emitRefinementRowForGeneration(origin, refinementOutcomeRow(result))
		for _, edit := range result.AppliedEdits {
			if edit.Applied {
				w.emitRefinementRowForGeneration(origin, refinementNoticeRow(result))
				break
			}
		}
		w.emitRefinementEventForGeneration(origin, map[string]any{
			"type": "refine_complete", "result": result,
		})
	}
	return map[string]any{"success": true, "data": result}
}

func refinementOutcomeRow(result core.RefinementResult) map[string]any {
	scope := core.HarnessScopeLocal
	if result.Scope != nil {
		scope = *result.Scope
	}
	details := map[string]any{
		"refinementId": result.ID, "summary": result.Summary,
		"scope": scope, "edits": result.AppliedEdits,
	}
	if result.RollbackOf != nil {
		details["rollbackOf"] = *result.RollbackOf
	}
	return map[string]any{
		"role": "custom", "customType": "refinement_outcome",
		"content": "Refinement complete: " + result.Summary,
		"display": true, "details": details, "timestamp": currentUnixMillis(),
	}
}

func refinementNoticeRow(result core.RefinementResult) map[string]any {
	scope := core.HarnessScopeLocal
	if result.Scope != nil {
		scope = *result.Scope
	}
	details := map[string]any{
		"refinementId": result.ID, "summary": result.Summary,
		"scope": scope, "edits": result.AppliedEdits, "source": "user",
	}
	if result.RollbackOf != nil {
		details["rollbackOf"] = *result.RollbackOf
	}
	return map[string]any{
		"role": "custom", "customType": "refinement_notice",
		"content": "[user-refinement]\n\n" + core.FormatRefinementNoticeBody(result),
		"display": false, "details": details, "timestamp": currentUnixMillis(),
	}
}

// HandleReload refreshes a live session's external inputs when its agent engine
// exposes the auth/settings reloader. Request credentials and model settings resolve
// per call and need no cached copy to refresh.
func (w *Worker) HandleReload() map[string]any {
	const command = "reload"
	if err := w.requireCreated(command); err != nil {
		return map[string]any{"success": false, "error": err.Error()}
	}
	reloader, ok := w.Engine.(LiveInputReloader)
	if !ok {
		return map[string]any{"success": false, "error": "session reload is unavailable"}
	}
	if err := ReloadLiveInputs(reloader); err != nil {
		return map[string]any{"success": false, "error": fmt.Sprintf("session reload failed: %s", err)}
	}
	return map[string]any{"success": true}
}

func rawJSON(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	return encoded
}

func currentUnixMillis() int64 { return time.Now().UnixMilli() }

func integerValue(value any) (int64, bool) {
	switch number := value.(type) {
	case int:
		return int64(number), true
	case int64:
		return number, true
	case uint64:
		return int64(number), number <= uint64(^uint64(0)>>1)
	case float64:
		return int64(number), number >= 0 && number == float64(int64(number))
	default:
		return 0, false
	}
}
