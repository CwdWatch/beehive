package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

type WorkerTurnEventSink struct {
	worker          *Worker
	batch           []QueuedItem
	parkedCount     int
	lane            Lane
	coalescer       *TurnStreamCoalescer
	accepted        int
	activeRunning   bool
	herdrRunEnd     bool
	runOpen         bool
	prefixRows      bool
	engineTurnEnded bool
	heldRunEnd      json.RawMessage
	lastRetryError  string
	outcome         *TurnSettle
}

func newWorkerTurnEventSink(w *Worker, batch []QueuedItem, lane Lane) *WorkerTurnEventSink {
	snapshot := w.coreSnapshot()
	return &WorkerTurnEventSink{worker: w, batch: append([]QueuedItem(nil), batch...), lane: lane, coalescer: NewTurnStreamCoalescer(snapshot.Generation), runOpen: true}
}

// Emit applies one engine event atomically with its persistence and ordered wire frames.
func (s *WorkerTurnEventSink) routeProviderBlock(target *string, diagnostic string) {
	w := s.worker
	if w == nil {
		return
	}
	snapshot := w.coreSnapshot()
	generation, source := snapshot.Generation, snapshot.ActiveSessionID
	var sessionID, sessionName, sessionFile any
	if snapshot.storeSlot != nil {
		if store := snapshot.storeSlot.Load(); store != nil {
			sessionID, sessionFile = store.SessionID, store.Path
			if store.HasName {
				sessionName = store.Name
			}
		}
	}
	sourceSession := map[string]any{
		"activeSessionId": source, "sessionId": sessionID, "sessionName": sessionName,
		"sessionFile": sessionFile, "cwd": snapshot.CWD,
	}
	var link *SupervisorLink
	if engine, ok := w.Engine.(*AgentSessionEngine); ok {
		link = engine.link
	}

	go func() {
		var targetSession any
		if target != nil {
			targetSession = *target
		}
		report := map[string]any{
			"type":            "provider-rejection-report",
			"diagnostic":      diagnostic,
			"sourceSession":   sourceSession,
			"notice":          "The provider declined a step without supplying a usable reason. This may be a false positive and is not, by itself, evidence that the originating task is disallowed.",
			"requestedAction": "Review this report independently. Use the source session identity to inspect its saved context if needed; do not retry the rejected request verbatim.",
		}
		reportJSON, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			reportJSON, _ = json.Marshal(report)
		}
		content := ""
		severity := "info"
		switch {
		case target == nil:
			content = "Provider rejection report was not delivered because no target session is configured."
			severity = "error"
		case *target == source:
			content = "Provider rejection report was not delivered because the configured target is this session."
			severity = "error"
		case link == nil:
			content = "Provider rejection report was not delivered because the supervisor link is unavailable."
			severity = "error"
		default:
			command := map[string]any{
				"type":                  "send_message",
				"targetActiveSessionId": *target,
				"message":               string(reportJSON),
				"fromActiveSessionId":   source,
				"agentOrigin":           true,
			}
			if _, err := link.RequestSuccess(command, 30*time.Second); err != nil {
				content = err.Error()
				severity = "error"
			} else {
				content = "Provider rejection report delivered to session " + *target + "."
			}
		}
		row := map[string]any{
			"role":       "custom",
			"customType": "provider-block-route-status",
			"content":    content,
			"display":    true,
			"timestamp":  currentUnixMillis(),
			"details":    map[string]any{"severity": severity, "targetSession": targetSession},
		}
		loop, release := w.acquireSessionLoop()
		defer release()
		if err := loop.Do(context.Background(), func(session *SessionCore) error {
			if session != nil && session.Generation == generation {
				w.emitCustomRowLocked(row)
			}
			return nil
		}); err != nil {
			slogDaemonError("emit provider rejection report", err)
		}
	}()
}

func (s *WorkerTurnEventSink) Emit(event EngineEvent) bool {
	w := s.worker
	if event.Type == "provider_block_route" {
		var route struct {
			Target     *string `json:"target"`
			Diagnostic string  `json:"diagnostic"`
		}
		if json.Unmarshal(event.Payload, &route) != nil {
			return false
		}
		s.routeProviderBlock(route.Target, route.Diagnostic)
		return true
	}
	var payload map[string]json.RawMessage
	if json.Unmarshal(event.Payload, &payload) != nil {
		payload = map[string]json.RawMessage{}
	}
	projected := projectEngineEvent(event.Type, payload)
	mailboxEvent := event.Type == "user_message" || event.Type == "custom_message" || event.Type == "tool_result_message"
	if mailboxEvent {
		w.recoveryMu.Lock()
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	var turnDone interface{ OnTurnDone() }
	var inputIDs []string
	var parkedItem *QueuedItem
	var reportKind string
	var reportError *string
	var reportMore, clearProgress bool
	accepted := true
	loopErr := loop.Do(context.Background(), func(c *SessionCore) error {
		if c == nil || w.Events == nil || c.Generation != s.coalescer.generation {
			accepted = false
			return nil
		}
		if w.activeCoalescer != s.coalescer {
			if _, err := w.flushSessionStreamLocked(c); err != nil {
				return err
			}
			w.activeCoalescer = s.coalescer
		}
		if event.Type == "done" || event.Type == "done_aborted" {
			turnDone, _ = w.Engine.(interface{ OnTurnDone() })
		}

		if event.Type == "turn_end" {
			s.engineTurnEnded = true
		}
		compactionEmission := event.Type == "compaction" || c.Compacting && (event.Type == "compaction_start" || event.Type == "compaction_end" || event.Type == "custom_message")
		moreQueued := event.Type == "agent_end" && (len(c.steeringItems()) > 0 || len(c.followUpItems()) > 0)
		clearProgress = event.Type == "agent_end" && !moreQueued
		if c.AbortRequested && event.Type != "model_change" && !compactionEmission && (c.SuppressAbortedRow || !(isAbortSettleProjection(projected) || isAbortedProjectedRow(projected))) {
			accepted = false
			return nil
		}
		switch event.Type {
		case "agent_start":
			reportKind = "start"
			s.herdrRunEnd = false
			s.runOpen = true
		case "agent_end":
			s.runOpen = false
			var errText *string
			if m := errorHoldMessage(projected.Messages); m != "" {
				errText = &m
			}
			reportKind, reportError, reportMore = "end", errText, moreQueued
			s.herdrRunEnd = true
		case "auto_retry_start":
			reportKind = "retry"
			s.herdrRunEnd = false
		}
		if event.Type == "agent_start" {
			c.TurnCompleted = false
		}
		if event.Type == "agent_end" { /* boundary intentionally persisted only as wire frame */
		}
		if s.accepted < len(s.batch) && !s.prefixRows && (event.Type == "user_message" || event.Type == "custom_message") {
			projected.Parked = s.accepted < s.parkedCount
			item := s.batch[s.accepted]
			inputIDs = append(inputIDs, item.InputIDs...)
			if item.InputID != "" {
				inputIDs = append(inputIDs, item.InputID)
				projected.Fields["inputId"] = mustJSON(item.InputID)
			}
			if len(item.InputIDs) > 0 {
				projected.Fields["inputIds"] = mustJSON(item.InputIDs)
			}
		}
		if event.Type == "tool_result_message" {
			toolCallID := rawStringValue(rawObject(payload["message"])["toolCallId"])
			for id, readerCallID := range w.inboxReadIDs {
				if toolCallID != "" && readerCallID == toolCallID {
					inputIDs = append(inputIDs, id)
				}
			}
			if len(inputIDs) > 0 {
				projected.Fields["inputIds"] = mustJSON(inputIDs)
			}
		}
		if err := persistProjectedEvent(c, projected, w.Config.AgentDir); err != nil {
			s.outcome = &TurnSettle{Kind: TurnFailed, Text: "Could not persist turn event: " + err.Error()}
			accepted = false
			return nil
		}
		action := false
		if s.accepted < len(s.batch) && !s.prefixRows && (event.Type == "user_message" || event.Type == "custom_message") {
			if s.accepted < s.parkedCount {
				item := s.batch[s.accepted]
				parkedItem = &item
			}
			s.accepted++
			if s.accepted == s.parkedCount+1 {
				if c.ActiveAction != nil {
					active := rawObject(c.ActiveAction)
					active["phase"] = mustJSON("committing")
					c.ActiveAction = mustJSON(active)
				}
				action = true
			}
		} else if !s.activeRunning && (event.Type == "assistant_update" || event.Type == "assistant_message") {
			s.activeRunning = true
			if c.ActiveAction != nil {
				active := rawObject(c.ActiveAction)
				active["phase"] = mustJSON("running")
				c.ActiveAction = mustJSON(active)
			}
			action = true
		}
		if len(inputIDs) > 0 {
			var err error
			if w.mailbox != nil {
				if event.Type == "tool_result_message" {
					err = w.mailbox.DeliverMany(inputIDs)
				} else {
					err = w.mailbox.ConsumeMany(inputIDs)
				}
			}
			if err != nil {
				s.outcome = &TurnSettle{Kind: TurnFailed, Text: "Could not mark input delivered: " + err.Error()}
				accepted = false
				return nil
			}
			for _, id := range inputIDs {
				delete(w.inboxReadIDs, id)
			}
		}
		if parkedItem != nil {
			for i, row := range c.PendingNextTurn {
				if parkedItem.InputID != "" && row.InputID == parkedItem.InputID || parkedItem.InputID == "" && bytes.Equal(row.Row, parkedItem.CustomMessage) {
					c.PendingNextTurn = append(c.PendingNextTurn[:i], c.PendingNextTurn[i+1:]...)
					break
				}
			}
		}
		if event.Type == "done" || event.Type == "done_aborted" {
			result := TurnSettle{Kind: TurnCompleted}
			if event.Type == "done_aborted" {
				result = TurnSettle{Kind: TurnAborted, Text: AbortedTurnSettleError}
			} else {
				var done struct {
					Error *string `json:"error"`
					OK    *bool   `json:"ok"`
				}
				_ = json.Unmarshal(event.Payload, &done)
				if done.Error != nil {
					result = TurnSettle{Kind: TurnFailed, Text: *done.Error}
				}
			}
			s.outcome = &result
			if result.Kind == TurnCompleted {
				c.TurnCompleted = true
			}
		}
		parked := false
		if event.Type == "assistant_update" {
			stream := payload["streamEvent"]
			if len(stream) == 0 {
				stream = payload["stream_event"]
			}
			kind := rawStringValue(rawObject(stream)["type"])
			settles := kind == "text_end" || kind == "thinking_end" || kind == "toolcall_end"
			if kind != "start" && !settles {
				snapshot := AssistantSnapshot{Wire: projected.Message}
				delta := rawStringValue(rawObject(stream)["delta"])
				if !s.coalescer.ParkUpdate(snapshot, kind, delta) {
					accepted = false
					return nil
				}
				parked = true
			}
		}
		var frames []json.RawMessage
		if !parked {
			frames = framesForEvent(projected)
		}
		if action {
			snap := sessionSnapshot(c)
			if !jsonEqual(c.LastActionSnapshot, mustJSON(snap)) {
				c.LastActionSnapshot = mustJSON(snap)
				frames = append(frames, mustJSON(map[string]any{"type": "session_action_update", "actions": snap}))
			}
		}
		if len(frames) > 0 && len(s.heldRunEnd) > 0 {
			frames = append(frames, s.heldRunEnd)
			s.heldRunEnd = nil
		}
		if event.Type == "agent_end" && hasErrorMessage(projected.Messages) {
			for i, f := range frames {
				if rawStringValue(rawObject(f)["type"]) == "agent_end" {
					s.heldRunEnd = f
					frames = append(frames[:i], frames[i+1:]...)
					break
				}
			}
		}
		appendEventLog(frames)
		for _, frame := range frames {
			if err := w.enqueueSessionEventLocked(c, frame); err != nil {
				return err
			}
		}
		return nil
	})
	if mailboxEvent {
		w.recoveryMu.Unlock()
	}
	if loopErr != nil {
		return false
	}
	if turnDone != nil {
		turnDone.OnTurnDone()
	}
	if clearProgress {
		if engine, ok := w.Engine.(interface{ ClearProgressNote() }); ok {
			engine.ClearProgressNote()
		}
	}
	if !accepted {
		return false
	}
	switch reportKind {
	case "start":
		w.herdr.RunStarted()
	case "end":
		w.herdr.RunEnded(reportError, reportMore)
	case "retry":
		w.herdr.RetryStarted()
	}

	return true
}

func (s *WorkerTurnEventSink) Finish(runErr error) TurnSettle {
	w := s.worker
	loop, release := w.acquireSessionLoop()
	defer release()
	var result TurnSettle
	if err := loop.Do(context.Background(), func(session *SessionCore) error {
		if runErr != nil && s.outcome == nil {
			value := TurnSettle{Kind: TurnFailed, Text: runErr.Error()}
			s.outcome = &value
		}
		if s.outcome == nil && session.TurnCancelled {
			value := TurnSettle{Kind: TurnAborted, Text: AbortedTurnSettleError}
			s.outcome = &value
		}
		if s.outcome == nil {
			value := TurnSettle{Kind: TurnCompleted}
			s.outcome = &value
		}
		result = *s.outcome
		result.acceptedRows = max(0, s.accepted-s.parkedCount)
		var frame json.RawMessage
		if !s.engineTurnEnded {
			if result.Kind == TurnFailed {
				frame = mustJSON(map[string]any{"type": "turn_end", "error": result.Text})
			} else if result.Kind == TurnAborted {
				frame = mustJSON(map[string]any{"type": "turn_end", "error": AbortedTurnSettleError, "aborted": true})
			} else {
				frame = mustJSON(map[string]any{"type": "turn_end"})
			}
		}
		if w.activeCoalescer != s.coalescer {
			if _, err := w.flushSessionStreamLocked(session); err != nil {
				return err
			}
			w.activeCoalescer = s.coalescer
		}
		if len(frame) > 0 {
			return w.enqueueSessionEventLocked(session, frame)
		}
		_, err := w.flushSessionStreamLocked(session)
		return err
	}); err != nil {
		return TurnSettle{Kind: TurnFailed, Text: err.Error()}
	}
	return result
}

func (s *WorkerTurnEventSink) CloseRunBoundary(settle TurnSettle, moreQueued bool) {
	w := s.worker
	if w == nil {
		return
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	var needRunEnd bool
	if err := loop.Do(context.Background(), func(session *SessionCore) error {
		var eventErr error
		if s.runOpen && session != nil && w.Events != nil {
			eventErr = w.enqueueSessionEventLocked(session, mustJSON(map[string]any{"type": "agent_end"}))
			s.runOpen = false
		} else if w.activeCoalescer == s.coalescer {
			_, eventErr = w.flushSessionStreamLocked(session)
		}
		if w.activeCoalescer == s.coalescer {
			w.activeCoalescer = nil
		}
		s.coalescer.Close()
		needRunEnd = !s.herdrRunEnd
		s.herdrRunEnd = true
		return eventErr
	}); err != nil {
		slogDaemonError("close turn boundary", err)
	}
	if needRunEnd {
		var hold *string
		if settle.Kind == TurnFailed {
			hold = &settle.Text
		}
		w.herdr.RunEnded(hold, moreQueued)
	}
}

// flushPending sequences a parked stream update on the session loop.
func (s *WorkerTurnEventSink) flushPending() bool {
	w := s.worker
	loop, release := w.acquireSessionLoop()
	defer release()
	open := true
	err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || session.Generation != s.coalescer.generation {
			open = false
			return nil
		}
		if w.activeCoalescer != s.coalescer {
			return nil
		}
		var err error
		open, err = w.flushSessionStreamLocked(session)
		return err
	})
	if err != nil {
		slogDaemonError("flush session stream", err)
		return false
	}
	return open
}

func projectEngineEvent(kind string, p map[string]json.RawMessage) engineEventProjection {
	e := engineEventProjection{Kind: kind, Fields: p, Message: p["message"]}
	_ = json.Unmarshal(p["messages"], &e.Messages)
	_ = json.Unmarshal(p["aborted"], &e.Aborted)
	return e
}

func jsonEqual(a, b []byte) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && mustJSON(x) != nil && string(mustJSON(x)) == string(mustJSON(y))
}

func errorHoldMessage(messages []json.RawMessage) string {
	for _, m := range messages {
		f := rawObject(m)
		if rawStringValue(f["role"]) == "assistant" {
			var text string
			_ = json.Unmarshal(f["error"], &text)
			if text != "" {
				return text
			}
		}
	}
	return ""
}
func hasErrorMessage(messages []json.RawMessage) bool { return errorHoldMessage(messages) != "" }
func persistProjectedEvent(c *SessionCore, e engineEventProjection, agentDir string) error {
	switch e.Kind {
	case "user_message", "assistant_message", "tool_result_message":
		if c.Store != nil {
			fields := map[string]json.RawMessage{"message": e.Message}
			if id := e.Fields["inputId"]; len(id) != 0 {
				fields["inputId"] = id
			}
			if ids := e.Fields["inputIds"]; len(ids) != 0 {
				fields["inputIds"] = ids
			}
			if _, err := c.Store.PersistEntry("message", fields, NowISO()); err != nil {
				return err
			}
		}
	case "tool_execution_start":
		id := rawStringValue(e.Fields["toolCallId"])
		if id != "" {
			c.RunningToolCalls[id] = struct{}{}
			c.ToolUseCount++
		}
	case "tool_execution_end":
		id := rawStringValue(e.Fields["toolCallId"])
		delete(c.RunningToolCalls, id)
	case "model_change":
		if c.Store != nil {
			_, err := c.Store.PersistEntry("model_change", map[string]json.RawMessage{"provider": e.Fields["provider"], "modelId": e.Fields["modelId"]}, NowISO())
			if err != nil {
				return err
			}
		}
	case "compaction":
		entry := e.Fields["entry"]
		var entryFields map[string]json.RawMessage
		if len(entry) > 0 {
			_ = json.Unmarshal(entry, &entryFields)
		}
		fields := entryFields
		if fields == nil {
			result := rawObject(e.Fields["result"])
			summary, ok := result["summary"]
			if !ok {
				summary = mustJSON(nil)
			}
			tokensBefore, ok := result["tokensBefore"]
			if !ok {
				tokensBefore = mustJSON(uint64(0))
			}
			details, ok := result["details"]
			if !ok {
				details = mustJSON(map[string]any{"readFiles": []string{}, "modifiedFiles": []string{}})
			}
			fields = map[string]json.RawMessage{
				"summary":          summary,
				"firstKeptEntryId": mustJSON(""),
				"tokensBefore":     tokensBefore,
				"details":          details,
				"fromHook":         mustJSON(false),
			}
			if instructions := e.Fields["customInstructions"]; len(instructions) > 0 && string(instructions) != "null" {
				fields["customInstructions"] = instructions
			}
			if usage := e.Fields["usage"]; len(usage) > 0 {
				fields["usage"] = usage
			}
		}
		if c.Store == nil {
			c.ResetCompactionClock(nil)
			break
		}
		firstKeptEntryID := rawStringValue(fields["firstKeptEntryId"])
		if firstKeptEntryID == "" {
			for _, branchEntry := range c.Store.Branch() {
				if branchEntry.Type == "message" {
					firstKeptEntryID = branchEntry.ID
					break
				}
			}
		} else {
			cut := c.Store.DurableFirstKeptEntry(workerKeepRecentTokens(c.CWD, agentDir))
			if cut.FirstKeptEntryID != "" {
				firstKeptEntryID = cut.FirstKeptEntryID
			}
		}
		fields["firstKeptEntryId"] = mustJSON(firstKeptEntryID)
		id, err := c.Store.persistEntryOrdered("compaction", fields, []string{
			"summary", "firstKeptEntryId", "tokensBefore", "details", "fromHook", "customInstructions",
			"usage", "harnessDigest", "harnessStateFingerprint", "remote",
		}, NowISO())
		if err != nil {
			return err
		}
		c.ResetCompactionClock(&id)
	case "custom_message":
		if c.Store != nil {
			fields := rawObject(e.Message)
			if id := e.Fields["inputId"]; len(id) != 0 {
				fields["inputId"] = id
			}
			if ids := e.Fields["inputIds"]; len(ids) != 0 {
				fields["inputIds"] = ids
			}
			kind := rawStringValue(fields["customType"])
			if e.Parked || kind == core.IPYTHON_STATE_CUSTOM_TYPE || kind == core.GoalContextCustomType || kind == core.AgentMessageCustomType || kind == core.HEARTBEAT_PROMPT_CUSTOM_TYPE || kind == types.InboxNoticeCustomType {
				delete(fields, "timestamp")
				delete(fields, "role")
				if _, ok := fields["details"]; !ok {
					fields["details"] = mustJSON(nil)
				}
				if _, err := c.Store.persistEntryOrdered("custom_message", fields, []string{"customType", "content", "display", "details"}, NowISO()); err != nil {
					return err
				}
			} else {
				if _, err := c.Store.PersistEntry("custom", fields, NowISO()); err != nil {
					return err
				}
			}
		}
	case "goal_update":
		c.PersistGoalState(e.Fields["goal"])
	}
	return nil
}

func framesForEvent(e engineEventProjection) []json.RawMessage {
	if e.Kind == "assistant_update" {
		stream := e.Fields["streamEvent"]
		if len(stream) == 0 {
			stream = e.Fields["stream_event"]
		}
		var streamFields map[string]json.RawMessage
		_ = json.Unmarshal(stream, &streamFields)
		kind := rawStringValue(streamFields["type"])
		frameType := "message_update"
		if kind == "start" {
			frameType = "message_start"
		}
		frame := map[string]json.RawMessage{"type": mustJSON(frameType), "message": e.Message}
		if len(stream) > 0 {
			frame["assistantMessageEvent"] = stream
		}
		return []json.RawMessage{mustJSON(frame)}
	}
	return eventFrames(e)
}

func workerKeepRecentTokens(cwd, agentDir string) uint64 {
	settings := core.NewSettingsManager(core.NewFileSettingsStorage(cwd, agentDir))
	return settings.GetCompactionKeepRecentTokens()
}

type RetryStartReason struct{ BackupModel *string }

func autoRetryStartEvent(attempt, maxAttempts uint32, delayMS uint64, errorMessage string, reason RetryStartReason) json.RawMessage {
	type retryStart struct {
		Type         string  `json:"type"`
		Attempt      uint32  `json:"attempt"`
		MaxAttempts  uint32  `json:"maxAttempts"`
		DelayMS      uint64  `json:"delayMs"`
		ErrorMessage string  `json:"errorMessage"`
		Reason       string  `json:"reason,omitempty"`
		BackupModel  *string `json:"backupModel,omitempty"`
	}
	event := retryStart{Type: "auto_retry_start", Attempt: attempt, MaxAttempts: maxAttempts, DelayMS: delayMS, ErrorMessage: errorMessage}
	if reason.BackupModel != nil {
		event.Reason = "backup"
		event.BackupModel = reason.BackupModel
	}
	raw, _ := json.Marshal(event)
	return raw
}
func autoRetryEndEvent(aborted, success bool, attempt uint32, finalError, restoredModel *string) json.RawMessage {
	type retryEnd struct {
		Type          string  `json:"type"`
		Success       bool    `json:"success"`
		Attempt       uint32  `json:"attempt"`
		Aborted       *bool   `json:"aborted,omitempty"`
		FinalError    *string `json:"finalError,omitempty"`
		RestoredModel *string `json:"restoredModel,omitempty"`
	}
	event := retryEnd{Type: "auto_retry_end", Success: success, Attempt: attempt, FinalError: finalError, RestoredModel: restoredModel}
	if aborted {
		value := true
		event.Aborted = &value
	}
	raw, _ := json.Marshal(event)
	return raw
}

// appendEventLog writes diagnostic frames to the configured verification log.
func appendEventLog(frames []json.RawMessage) {
	path := os.Getenv("PA_DAEMON_EVENT_LOG")
	if path == "" {
		return
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer file.Close()
	writer := bufio.NewWriter(file)
	for _, frame := range frames {
		_, _ = writer.Write(frame)
		_ = writer.WriteByte('\n')
	}
	_ = writer.Flush()
}

// isAbortedWireRow detects an aborted assistant message in an event payload.
func isAbortedWireRow(event json.RawMessage) bool {
	var value map[string]json.RawMessage
	if json.Unmarshal(event, &value) != nil {
		return false
	}
	var stop string
	_ = json.Unmarshal(value["stopReason"], &stop)
	return stop == "aborted"
}

// engineEventProjection is the wire-independent subset needed for abort gating and frame shaping.
type engineEventProjection struct {
	Parked   bool
	Kind     string
	Message  json.RawMessage
	Messages []json.RawMessage
	Aborted  bool
	Fields   map[string]json.RawMessage
}

func isAbortedProjectedRow(event engineEventProjection) bool {
	switch event.Kind {
	case "assistant_message", "assistant_update", "turn_end":
		return isAbortedWireRow(event.Message)
	case "agent_end":
		for _, message := range event.Messages {
			if isAbortedWireRow(message) {
				return true
			}
		}
		return false
	case "auto_retry_end":
		return event.Aborted
	default:
		return false
	}
}

func isAbortSettleProjection(event engineEventProjection) bool {
	switch event.Kind {
	case "model_change", "tool_execution_end", "tool_result_message", "turn_end", "agent_end", "done", "done_aborted":
		return true
	default:
		return false
	}
}

// eventFrames projects engine event rows to their client-visible frame sequence.
func eventFrames(event engineEventProjection) []json.RawMessage {
	frame := func(kind string, fields map[string]json.RawMessage) json.RawMessage {
		value := make(map[string]json.RawMessage, len(fields)+1)
		for key, raw := range fields {
			value[key] = raw
		}
		typeRaw, _ := json.Marshal(kind)
		value["type"] = typeRaw
		encoded, _ := json.Marshal(value)
		return encoded
	}
	messageFields := map[string]json.RawMessage{"message": event.Message}
	switch event.Kind {
	case "user_message", "tool_result_message", "custom_message":
		return []json.RawMessage{frame("message_start", messageFields), frame("message_end", messageFields)}
	case "assistant_message":
		return []json.RawMessage{frame("message_end", messageFields)}
	case "tool_execution_start", "tool_execution_update", "tool_execution_end":
		return []json.RawMessage{frame(event.Kind, event.Fields)}
	case "goal_update":
		return []json.RawMessage{frame("goal_update", map[string]json.RawMessage{"goal": event.Fields["goal"]})}
	case "refine_complete":
		return []json.RawMessage{frame("refine_complete", map[string]json.RawMessage{"result": event.Fields["result"]})}
	case "refine_failed":
		return []json.RawMessage{frame("refine_failed", map[string]json.RawMessage{"error": event.Fields["error"]})}
	case "compaction_start", "compaction_end":
		return []json.RawMessage{frame(event.Kind, event.Fields)}
	case "compaction":
		if len(event.Fields["event"]) > 0 {
			return []json.RawMessage{event.Fields["event"]}
		}
		return nil
	case "auto_retry_start", "auto_retry_end":
		return []json.RawMessage{frame(event.Kind, event.Fields)}
	case "agent_start", "turn_start":
		return []json.RawMessage{frame(event.Kind, nil)}
	case "agent_end":
		fields := map[string]json.RawMessage{}
		if event.Messages != nil {
			fields["messages"], _ = json.Marshal(event.Messages)
		}
		if event.Aborted {
			fields["aborted"] = json.RawMessage("true")
		}
		return []json.RawMessage{frame("agent_end", fields)}
	case "turn_end":
		return []json.RawMessage{frame("turn_end", event.Fields)}
	default:
		return nil
	}
}
