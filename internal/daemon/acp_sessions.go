package daemon

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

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
		if n >= 0 && n < math.Exp2(64) && math.Trunc(n) == n {
			return n
		}
	case int:
		if n >= 0 {
			return float64(n)
		}
	case int64:
		if n >= 0 {
			return float64(n)
		}
	case uint64:
		return float64(n)
	case json.Number:
		value, err := strconv.ParseUint(string(n), 10, 64)
		if err == nil {
			return float64(value)
		}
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

// AcpHistoryUpdates replays stored messages through the same mapping as live events.
func AcpHistoryUpdates(messages []map[string]any, mapping *AcpWireMappingState) []map[string]any {
	updates := []map[string]any{}
	for _, message := range messages {
		var events []map[string]any
		switch message["role"] {
		case "user":
			if text := acpContentText(message["content"]); text != "" {
				updates = append(updates, AcpUserMessageChunk(NewAcpTextBlock(text)).ToBareValue())
			}
			continue
		case "assistant":
			events = AcpAssistantEvents(message)
		case "toolResult":
			events = []map[string]any{{"type": "tool_execution_end", "toolCallId": message["toolCallId"], "result": map[string]any{"content": message["content"], "details": message["details"]}, "isError": message["isError"]}}
		}
		for _, event := range events {
			for _, update := range AcpWireUpdates(event, mapping) {
				updates = append(updates, update.ToBareValue())
			}
		}
	}
	return updates
}
func acpContentText(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	blocks, _ := value.([]any)
	var texts []string
	for _, raw := range blocks {
		b, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		switch b["type"] {
		case "text":
			text, ok := b["text"].(string)
			if !ok {
				return ""
			}
			if signature := b["textSignature"]; signature != nil {
				if _, ok := signature.(string); !ok {
					return ""
				}
			}
			texts = append(texts, text)
		case "image":
			_, dataOK := b["data"].(string)
			_, mimeOK := b["mimeType"].(string)
			if !dataOK || !mimeOK {
				return ""
			}
		}
	}
	return strings.Join(texts, " ")
}

// AcpSavedSessionBackend is the catalog/session portion of the daemon wire API.
// OpenSavedSession uses the selected catalog row's saved cwd and opens its
// saved path as a resident session. A nil createCommand means the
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
	OpenSavedSession(row map[string]any, createCommand any) (AcpDaemonBinding, []map[string]any, error)
}

type acpListSession struct {
	SessionID any     `json:"sessionId"`
	Cwd       any     `json:"cwd"`
	Title     *string `json:"title,omitempty"`
	UpdatedAt *string `json:"updatedAt,omitempty"`
}

type acpListResult struct {
	Sessions   []acpListSession `json:"sessions"`
	NextCursor *any             `json:"nextCursor,omitempty"`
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
	sessions := []acpListSession{}
	for _, raw := range rows {
		row, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if cwd != nil {
			rowCwd, ok := row["cwd"].(string)
			if !ok || !AcpSameCwd(*cwd, rowCwd) {
				continue
			}
		}
		if info := AcpSessionInfo(row); info != nil {
			session := acpListSession{SessionID: info["sessionId"], Cwd: info["cwd"]}
			if title, ok := info["title"].(string); ok {
				session.Title = &title
			}
			if updated, ok := info["updatedAt"].(string); ok {
				session.UpdatedAt = &updated
			}
			sessions = append(sessions, session)
		}
	}
	result := acpListResult{Sessions: sessions}
	if next, ok := page["nextCursor"]; ok {
		result.NextCursor = &next
	}
	sendAcpFrame(sink, AcpJSONRPCResponse(id, result))
}

// AcpHandleSessionLoad reserves the slot, opens a catalog row, checks its MCP
// servers against the saved cwd, and returns the replayable conversation.
func AcpHandleSessionLoad(id any, params map[string]any, state *AcpDaemonState, backend AcpSavedSessionBackend, sink AcpFrameSink) (AcpDaemonBinding, []map[string]any, bool) {
	if !state.AcpReserveSessionSlot() {
		sendAcpFrame(sink, ErrorResponse(id, INTERNAL_ERROR, "Internal error", map[string]any{"details": "beehive ACP mode hosts one session per connection; start another beehive process for a second session"}))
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
	binding, history, err := backend.OpenSavedSession(selected, nil)
	if err != nil {
		state.AcpReleaseSessionReservation()
		idFrame(sink, AcpInternalError(id, err.Error()))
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
