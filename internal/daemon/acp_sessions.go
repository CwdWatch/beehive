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
