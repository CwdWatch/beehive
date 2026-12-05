package daemon

import "encoding/json"

const AcpListPageFiles uint64 = 100

// AcpSessionInfo converts a saved-session catalog row to the ACP list shape.
func AcpSessionInfo(row map[string]any) map[string]any {
	if number(row["rlmDepth"]) != 0 || number(row["messageCount"]) == 0 {
		return nil
	}
	id := row["id"]
	cwd := row["cwd"]
	out := map[string]any{"sessionId": id, "cwd": cwd}
	if title, ok := row["name"].(string); ok {
		out["title"] = title
	} else if title, ok := row["firstMessage"].(string); ok {
		out["title"] = title
	}
	if modified, ok := row["modified"].(string); ok && modified != "" {
		out["updatedAt"] = modified
	}
	return out
}
func number(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case uint64:
		return float64(n)
	}
	return 0
}

// AcpAssistantEvents expands a stored assistant message into the live event sequence.
func AcpAssistantEvents(message map[string]any) []map[string]any {
	role := map[string]any{"role": "assistant"}
	blocks, _ := message["content"].([]any)
	events := []map[string]any{{"type": "message_start", "message": role}}
	for _, raw := range blocks {
		block, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		typ, _ := block["type"].(string)
		var delta map[string]any
		switch typ {
		case "text":
			delta = map[string]any{"type": "text_delta", "delta": block["text"]}
		case "thinking":
			delta = map[string]any{"type": "thinking_delta", "delta": block["thinking"]}
		default:
			continue
		}
		events = append(events, map[string]any{"type": "message_update", "message": role, "assistantMessageEvent": delta})
	}
	events = append(events, map[string]any{"type": "message_end", "message": role})
	for _, raw := range blocks {
		block, ok := raw.(map[string]any)
		if ok && block["type"] == "toolCall" {
			events = append(events, map[string]any{"type": "tool_execution_start", "toolCallId": block["id"], "toolName": block["name"], "args": block["arguments"]})
		}
	}
	return events
}

// AcpHistoryUpdates replays the stored conversation as ACP update values.
// It preserves user text, assistant text/thinking and tool-call/result order.
func AcpHistoryUpdates(messages []map[string]any) []map[string]any {
	updates := []map[string]any{}
	for _, message := range messages {
		switch message["role"] {
		case "user":
			if text := acpContentText(message["content"]); text != "" {
				updates = append(updates, map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": text}})
			}
		case "assistant":
			for _, event := range AcpAssistantEvents(message) {
				switch event["type"] {
				case "message_update":
					delta := event["assistantMessageEvent"].(map[string]any)
					kind := map[string]string{"text_delta": "agent_message_chunk", "thinking_delta": "agent_thought_chunk"}[delta["type"].(string)]
					updates = append(updates, map[string]any{"sessionUpdate": kind, "content": map[string]any{"type": "text", "text": delta["delta"]}})
				case "tool_execution_start":
					updates = append(updates, map[string]any{"sessionUpdate": "tool_call", "toolCallId": event["toolCallId"], "title": event["toolName"], "rawInput": event["args"]})
				}
			}
		case "toolResult":
			updates = append(updates, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": message["toolCallId"], "status": "completed", "content": message["content"], "isError": message["isError"]})
		}
	}
	return updates
}
func acpContentText(value any) string {
	blocks, _ := value.([]any)
	var text string
	for _, raw := range blocks {
		b, ok := raw.(map[string]any)
		if !ok || b["type"] != "text" {
			continue
		}
		if s, ok := b["text"].(string); ok {
			text += s
		}
	}
	return text
}

// AcpSavedSessionBackend is the catalog/session portion of the daemon wire API.
// OpenSavedSession resolves the catalog row by sessionID, uses its saved cwd,
// and opens its saved path as a resident session. A nil createCommand means the
// backend must construct that default resident Create command from the saved
// row (including the saved path and cwd); a non-nil value, when supplied by a
// caller, is the Create command to use instead. Opening must reuse the worker
// already serving that path when possible. If the returned active session is
// not already the connection's active session, the backend must attach it.
// The returned binding and history must describe the opened session. If
// history retrieval fails after attaching a different session, the backend
// must detach it before returning the error. The caller only adopts the new
// binding after admission succeeds.
type AcpSavedSessionBackend interface {
	ListSavedSessions(activeSessionID string, limit uint64, cursor *string) (map[string]any, error)
	OpenSavedSession(sessionID, cwd string, createCommand any) (AcpDaemonBinding, []map[string]any, error)
}

// AcpHandleSessionList builds a cursor page and applies ACP cwd filtering.
func AcpHandleSessionList(id any, params map[string]any, state *AcpDaemonState, backend AcpSavedSessionBackend, sink AcpFrameSink) {
	state.mu.Lock()
	active := state.Binding.ActiveSessionID
	state.mu.Unlock()
	var cursor *string
	if v, ok := params["cursor"].(string); ok {
		cursor = &v
	}
	page, err := backend.ListSavedSessions(active, AcpListPageFiles, cursor)
	if err != nil {
		sendAcpFrame(sink, AcpInternalError(id, err.Error()))
		return
	}
	var cwd *string
	if v, ok := params["cwd"].(string); ok {
		cwd = &v
	}
	rows, _ := page["sessions"].([]any)
	sessions := []map[string]any{}
	for _, raw := range rows {
		row, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if cwd != nil {
			rowCwd, _ := row["cwd"].(string)
			if rowCwd == "" || !AcpSameCwd(*cwd, rowCwd) {
				continue
			}
		}
		if info := AcpSessionInfo(row); info != nil {
			sessions = append(sessions, info)
		}
	}
	result := map[string]any{"sessions": sessions}
	if next, ok := page["nextCursor"]; ok {
		result["nextCursor"] = next
	}
	sendAcpFrame(sink, AcpJSONRPCResponse(id, result))
}

// AcpHandleSessionLoad reserves the slot, opens a catalog row, checks its MCP
// servers against the saved cwd, and returns the replayable conversation.
func AcpHandleSessionLoad(id any, params map[string]any, state *AcpDaemonState, backend AcpSavedSessionBackend, sink AcpFrameSink) (AcpDaemonBinding, []map[string]any, bool) {
	if !state.AcpReserveSessionSlot() {
		sendAcpFrame(sink, ErrorResponse(id, INTERNAL_ERROR, "Internal error", map[string]any{"details": "beehive ACP mode hosts one session per connection"}))
		return AcpDaemonBinding{}, nil, false
	}
	sessionID, _ := params["sessionId"].(string)
	catalog, err := backend.ListSavedSessions(state.Binding.ActiveSessionID, 0, nil)
	if err != nil {
		state.AcpReleaseSessionReservation()
		sendAcpFrame(sink, AcpInternalError(id, err.Error()))
		return AcpDaemonBinding{}, nil, false
	}
	rows, _ := catalog["sessions"].([]any)
	var selected map[string]any
	for _, raw := range rows {
		row, ok := raw.(map[string]any)
		if ok && row["id"] == sessionID {
			selected = row
			break
		}
	}
	if selected == nil {
		state.AcpReleaseSessionReservation()
		sendAcpFrame(sink, ErrorResponse(id, INVALID_PARAMS, "Invalid params", map[string]any{"reason": "Unknown session: " + sessionID}))
		return AcpDaemonBinding{}, nil, false
	}
	cwd, _ := selected["cwd"].(string)
	if _, err := ResolveAcpMcpServers(asAnySlice(params["mcpServers"]), cwd); err != nil {
		state.AcpReleaseSessionReservation()
		sendAcpFrame(sink, ErrorResponse(id, INVALID_PARAMS, "Invalid params", map[string]any{"reason": err.Error()}))
		return AcpDaemonBinding{}, nil, false
	}
	binding, history, err := backend.OpenSavedSession(sessionID, cwd, nil)
	if err != nil {
		state.AcpReleaseSessionReservation()
		sendAcpFrame(idFrame(sink, id, AcpInternalError(id, err.Error())))
		return AcpDaemonBinding{}, nil, false
	}
	return binding, history, true
}
func sendAcpFrame(sink AcpFrameSink, frame map[string]any) {
	if sink == nil {
		return
	}
	defer func() { _ = recover() }()
	sink <- frame
}
func idFrame(sink AcpFrameSink, frame map[string]any) map[string]any {
	sendAcpFrame(sink, frame)
	return frame
}
func asAnySlice(v any) []any {
	if v == nil {
		return nil
	}
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func AcpSavedSessionInfoJSON(row json.RawMessage) (json.RawMessage, bool) {
	var value map[string]any
	if json.Unmarshal(row, &value) != nil {
		return nil, false
	}
	info := AcpSessionInfo(value)
	if info == nil {
		return nil, false
	}
	out, err := json.Marshal(info)
	return out, err == nil
}
