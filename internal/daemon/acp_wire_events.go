package daemon

import (
	"fmt"
	"strings"
)

type AcpWireMappingState struct {
	nextAssistantMessageSequence uint64
	ActiveAssistantMessageID     string
	ActiveBashRunID              string
}

func (s *AcpWireMappingState) startAssistantMessage() string {
	s.nextAssistantMessageSequence++
	s.ActiveAssistantMessageID = fmt.Sprintf("beehive-assistant-%d", s.nextAssistantMessageSequence)
	return s.ActiveAssistantMessageID
}
func (s *AcpWireMappingState) messageStarted() string {
	if s.ActiveAssistantMessageID == "" {
		return s.startAssistantMessage()
	}
	return s.ActiveAssistantMessageID
}
func AcpWireUpdates(event map[string]any, state *AcpWireMappingState) []AcpSessionUpdate {
	if state == nil {
		state = &AcpWireMappingState{}
	}
	switch event["type"] {
	case "message_start":
		if eventRole(event) == "assistant" {
			state.startAssistantMessage()
		}
		return nil
	case "message_update":
		if eventRole(event) != "assistant" {
			return nil
		}
		delta, _ := event["assistantMessageEvent"].(map[string]any)
		text, _ := delta["delta"].(string)
		if text == "" {
			return nil
		}
		content := NewAcpTextBlock(text)
		switch delta["type"] {
		case "text_delta":
			return []AcpSessionUpdate{AcpAgentMessageChunk(state.messageStarted(), content)}
		case "thinking_delta":
			return []AcpSessionUpdate{AcpAgentThoughtChunk(state.messageStarted(), content)}
		}
	case "message_end":
		if eventRole(event) == "assistant" {
			state.ActiveAssistantMessageID = ""
		}
		return nil
	case "tool_execution_start":
		id := strValue(event["toolCallId"])
		name := strValue(event["toolName"])
		args := event["args"]
		if args == nil {
			args = map[string]any{}
		}
		title := name
		if name == "python_repl" || strings.HasPrefix(name, "python_") {
			title = "Python cell"
			if a, ok := args.(map[string]any); ok {
				if code, ok := a["code"]; ok {
					args = map[string]any{"code": code}
				}
			}
		}
		return []AcpSessionUpdate{AcpUpdate("tool_call", map[string]any{"toolCallId": id, "title": title, "kind": AcpToolKindOf(name), "status": AcpToolInProgress, "rawInput": args})}
	case "tool_execution_end":
		status := AcpToolCompleted
		if event["isError"] == true {
			status = AcpToolFailed
		}
		fields := map[string]any{"toolCallId": strValue(event["toolCallId"]), "status": status}
		if text := AcpToolResultText(event["result"]); text != "" {
			fields["content"] = []AcpToolCallContent{NewAcpToolCallContent(text)}
		}
		return []AcpSessionUpdate{AcpUpdate("tool_call_update", fields)}
	case "bash_start":
		command := strValue(event["command"])
		id, has := event["runId"].(string)
		if has {
			state.ActiveBashRunID = id
		}
		return []AcpSessionUpdate{AcpUpdate("tool_call", map[string]any{"toolCallId": AcpBashToolCallID(id, has), "title": command, "kind": AcpToolExecute, "status": AcpToolInProgress, "rawInput": map[string]any{"command": command}})}
	case "bash_output":
		return []AcpSessionUpdate{AcpToolCallUpdate(AcpBashToolCallID(state.ActiveBashRunID, state.ActiveBashRunID != ""), ptrAcpStatus(AcpToolInProgress), []AcpToolCallContent{NewAcpToolCallContent(strValue(event["chunk"]))}, nil)}
	case "bash_end":
		id, has := event["runId"].(string)
		if state.ActiveBashRunID == id {
			state.ActiveBashRunID = ""
		}
		status := AcpToolFailed
		if event["exitCode"] == float64(0) || event["exitCode"] == int(0) {
			if event["cancelled"] != true {
				status = AcpToolCompleted
			}
		}
		return []AcpSessionUpdate{AcpToolCallUpdate(AcpBashToolCallID(id, has), ptrAcpStatus(status), nil, nil)}
	}
	return nil
}
func eventRole(event map[string]any) string {
	m, _ := event["message"].(map[string]any)
	r, _ := m["role"].(string)
	return r
}
func strValue(v any) string                       { s, _ := v.(string); return s }
func ptrAcpStatus(s AcpToolStatus) *AcpToolStatus { return &s }
func AcpBashToolCallID(id string, hasID bool) string {
	if !hasID {
		return "beehive-bash"
	}
	return "beehive-bash-" + id
}
func AcpToolResultText(v any) string {
	if m, ok := v.(map[string]any); ok {
		if s, ok := m["text"].(string); ok {
			return s
		}
		return AcpContentText(m["content"])
	}
	return AcpContentText(v)
}
func AcpContentText(v any) string {
	blocks, ok := v.([]any)
	if !ok {
		return ""
	}
	var out strings.Builder
	for _, raw := range blocks {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if m["type"] == "text" {
			out.WriteString(strValue(m["text"]))
		}
	}
	return out.String()
}
