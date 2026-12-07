package core

import (
	"bytes"
	"encoding/json"
	agent "github.com/csmoke66/beehive/internal/agent"
)

func AssistantMessageEventJSON(e agent.AssistantMessageEvent) map[string]any {
	v := map[string]any{"contentIndex": e.ContentIndex}
	switch e.Kind {
	case "textStart":
		v["type"] = "text_start"
	case "textDelta":
		v["type"] = "text_delta"
		v["delta"] = e.Delta
	case "textEnd":
		v["type"] = "text_end"
		v["content"] = e.Content
	case "thinkingStart":
		v["type"] = "thinking_start"
	case "thinkingDelta":
		v["type"] = "thinking_delta"
		v["delta"] = e.Delta
	case "thinkingEnd":
		v["type"] = "thinking_end"
		v["content"] = thinkingBlockText(e.Partial, e.ContentIndex)
	case "toolCallStart":
		v["type"] = "toolcall_start"
	case "toolCallDelta":
		v["type"] = "toolcall_delta"
		v["delta"] = e.Delta
	case "toolCallEnd":
		v["type"] = "toolcall_end"
		if e.ToolCall != nil {
			c := map[string]any{
				"type": "toolCall", "id": e.ToolCall.ID, "name": e.ToolCall.Name,
				"arguments": e.ToolCall.Arguments,
			}
			if e.ToolCall.ThoughtSignature != nil {
				c["thoughtSignature"] = *e.ToolCall.ThoughtSignature
			}
			v["toolCall"] = c
		}
	default:
		return nil
	}
	return v
}

// AgentEventJSON serializes one agent-loop event to the session_event wire shape.
func AgentEventJSON(e agent.AgentEvent) map[string]any {
	messageValue := func(m *agent.AgentMessage) any {
		if m == nil {
			return nil
		}
		raw, err := json.Marshal(m)
		if err != nil {
			return nil
		}
		var value any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if decoder.Decode(&value) != nil {
			return nil
		}
		return value
	}
	switch e.Kind {
	case "agentStart":
		return map[string]any{"type": "agent_start"}
	case "agentEnd":
		messages := e.Messages
		if messages == nil {
			messages = []agent.AgentMessage{}
		}
		v := map[string]any{"type": "agent_end", "messages": messages}
		if e.Aborted {
			v["aborted"] = true
		}
		return v
	case "turnStart":
		return map[string]any{"type": "turn_start"}
	case "turnEnd":
		toolResults := e.ToolResults
		if toolResults == nil {
			toolResults = []agent.ToolResultMessage{}
		}
		return map[string]any{"type": "turn_end", "message": messageValue(e.Message), "toolResults": toolResults}
	case "messageStart":
		return map[string]any{"type": "message_start", "message": messageValue(e.Message)}
	case "messageUpdate":
		if e.AssistantEvent == nil {
			return nil
		}
		delta := AssistantMessageEventJSON(*e.AssistantEvent)
		if delta == nil {
			return nil
		}
		return map[string]any{"type": "message_update", "message": messageValue(e.Message), "assistantMessageEvent": delta}
	case "messageEnd":
		return map[string]any{"type": "message_end", "message": messageValue(e.Message)}
	case "toolExecutionStart":
		return map[string]any{"type": "tool_execution_start", "toolCallId": e.ToolCallID, "toolName": e.ToolName, "args": e.Args}
	case "toolExecutionProgress":
		return map[string]any{"type": "tool_execution_progress", "toolCallId": e.ToolCallID, "toolName": e.ToolName, "elapsedMs": e.ElapsedMS}
	case "toolExecutionUpdate":
		return map[string]any{"type": "tool_execution_update", "toolCallId": e.ToolCallID, "toolName": e.ToolName, "args": e.Args, "partialResult": e.PartialResult}
	case "toolExecutionEnd":
		return map[string]any{"type": "tool_execution_end", "toolCallId": e.ToolCallID, "toolName": e.ToolName, "result": e.Result, "isError": e.IsError}
	default:
		return nil
	}
}

func thinkingBlockText(m *agent.AssistantMessage, index int) string {
	if m == nil || index < 0 || index >= len(m.Content) {
		return ""
	}
	c := m.Content[index]
	if c.Thinking != nil {
		return c.Thinking.Thinking
	}
	return ""
}
