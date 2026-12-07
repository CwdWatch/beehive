package daemon

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

type AcpWireMappingState struct {
	nextAssistantMessageSequence uint64
	ActiveAssistantMessageID     string
	ActiveBashRunID              string
	hasActiveBashRunID           bool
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
		messageID := state.messageStarted()
		switch delta["type"] {
		case "text_delta":
			return []AcpSessionUpdate{AcpAgentMessageChunk(messageID, content)}
		case "thinking_delta":
			return []AcpSessionUpdate{AcpAgentThoughtChunk(messageID, content)}
		}
	case "message_end":
		if eventRole(event) == "assistant" {
			state.ActiveAssistantMessageID = ""
		}
		return nil
	case "goal_update":
		return acpGoalUpdate(event)
	case "compaction_end":
		return acpCompactionUpdate(event)
	case "rlm_child_update":
		return acpChildUpdate(event)
	case "refine_complete":
		return acpRefineComplete(event)
	case "refine_failed":
		return acpRefineFailed(event)
	case "ipython_sent_agent_message":
		return acpAgentMessageUpdate(event)
	case "tool_execution_start":
		id := strValue(event["toolCallId"])
		name := strValue(event["toolName"])
		args := event["args"]
		title := name
		if name == "python_repl" || name == "python" || name == "ipython" {
			title = "Python cell"
			if a, ok := args.(map[string]any); ok {
				if code, ok := a["code"].(string); ok {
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
		if rich := acpIpythonRichOutput(event["result"]); rich != nil {
			fields["_meta"] = BeehiveMeta(BeehiveSessionMeta{Ipython: rich})
		}
		return []AcpSessionUpdate{AcpUpdate("tool_call_update", fields)}
	case "bash_start":
		command := strValue(event["command"])
		id, has := event["runId"].(string)
		state.ActiveBashRunID = id
		state.hasActiveBashRunID = has
		return []AcpSessionUpdate{AcpUpdate("tool_call", map[string]any{"toolCallId": AcpBashToolCallID(id, has), "title": command, "kind": AcpToolExecute, "status": AcpToolInProgress, "rawInput": map[string]any{"command": command}})}
	case "bash_output":
		return []AcpSessionUpdate{AcpToolCallUpdate(AcpBashToolCallID(state.ActiveBashRunID, state.hasActiveBashRunID), ptrAcpStatus(AcpToolInProgress), []AcpToolCallContent{NewAcpToolCallContent(strValue(event["chunk"]))}, nil)}
	case "bash_end":
		id, has := event["runId"].(string)
		if state.hasActiveBashRunID == has && state.ActiveBashRunID == id {
			state.ActiveBashRunID = ""
			state.hasActiveBashRunID = false
		}
		status := AcpToolFailed
		if event["exitCode"] == float64(0) || event["exitCode"] == int(0) || event["exitCode"] == json.Number("0") {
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
		if s, ok := m["output"].(string); ok {
			if s != "" {
				return s
			}
			return ""
		}
		return AcpContentText(m["content"])
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
func AcpContentText(v any) string {
	blocks, ok := v.([]any)
	if !ok {
		return ""
	}
	var parts []string
	for _, raw := range blocks {
		m, ok := raw.(map[string]any)
		if !ok || m["type"] != "text" {
			continue
		}
		if text := strValue(m["text"]); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

func acpMetaInfo(meta BeehiveSessionMeta) []AcpSessionUpdate {
	return []AcpSessionUpdate{AcpSessionInfoUpdate(BeehiveMeta(meta))}
}
func acpGoalUpdate(e map[string]any) []AcpSessionUpdate {
	g, _ := e["goal"].(map[string]any)
	return acpMetaInfo(BeehiveSessionMeta{Goal: &BeehiveGoalMeta{Status: strValue(g["status"]), Objective: acpWireStringPtr(g["objective"]), TokenBudget: acpWireUintPtr(g["tokenBudget"]), TokensUsed: acpWireUintPtr(g["tokensUsed"])}})
}
func acpCompactionUpdate(e map[string]any) []AcpSessionUpdate {
	r, _ := e["result"].(map[string]any)
	return acpMetaInfo(BeehiveSessionMeta{Compaction: &BeehiveCompactionMeta{TokensBefore: acpWireUintPtr(r["tokensBefore"]), Summary: acpWireStringPtr(r["summary"])}})
}
func acpChildUpdate(e map[string]any) []AcpSessionUpdate {
	c, _ := e["child"].(map[string]any)
	sub := []BeehiveSubagentMeta{{ID: strValue(c["id"]), SessionName: acpWireStringPtr(c["sessionName"]), Status: strValue(c["status"]), Model: acpWireStringPtr(c["model"]), TokenCount: acpWireUintPtr(c["tokenCount"]), Error: acpWireStringPtr(c["error"])}}
	return acpMetaInfo(BeehiveSessionMeta{Subagents: &sub})
}
func acpRefineComplete(e map[string]any) []AcpSessionUpdate {
	r, _ := e["result"].(map[string]any)
	var changes []string
	var cp *[]string
	if rows, ok := r["appliedEdits"].([]any); ok {
		changes = []string{}
		for _, raw := range rows {
			edit, ok := raw.(map[string]any)
			if !ok || edit["applied"] != true {
				continue
			}
			a, aok := edit["action"].(string)
			k, kok := edit["kind"].(string)
			id, iok := edit["id"].(string)
			if aok && kok && iok {
				changes = append(changes, a+" "+k+":"+id)
			}
		}
	}
	if changes != nil {
		cp = &changes
	}
	return acpMetaInfo(BeehiveSessionMeta{Refinement: &BeehiveRefinementMeta{Status: "complete", Summary: acpWireStringPtr(r["summary"]), Changes: cp}})
}
func acpRefineFailed(e map[string]any) []AcpSessionUpdate {
	return acpMetaInfo(BeehiveSessionMeta{Refinement: &BeehiveRefinementMeta{Status: "failed", Error: acpWireStringPtr(e["error"])}})
}
func acpAgentMessageUpdate(e map[string]any) []AcpSessionUpdate {
	m, _ := e["message"].(map[string]any)
	targetMap, _ := m["target"].(map[string]any)
	target := acpWireStringPtr(targetMap["sessionName"])
	if target == nil {
		target = acpWireStringPtr(targetMap["sessionId"])
	}
	return acpMetaInfo(BeehiveSessionMeta{AgentMessage: &BeehiveAgentMessageMeta{ToolCallID: strValue(e["toolCallId"]), Target: target, DeliveryStatus: acpWireStringPtr(m["deliveryStatus"])}})
}
func acpWireStringPtr(v any) *string {
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}
func acpWireUintPtr(v any) *uint64 {
	switch n := v.(type) {
	case json.Number:
		if value, err := strconv.ParseUint(string(n), 10, 64); err == nil {
			return u64(value)
		}
	case uint64:
		return &n
	case uint:
		return u64(uint64(n))
	case int:
		if n >= 0 {
			return u64(uint64(n))
		}
	case int64:
		if n >= 0 {
			return u64(uint64(n))
		}
	case float64:
		if n >= 0 && n == float64(uint64(n)) {
			return u64(uint64(n))
		}
	}
	return nil
}
func u64(n uint64) *uint64 { return &n }
func acpIpythonRichOutput(v any) any {
	result, _ := v.(map[string]any)
	details, _ := result["details"].(map[string]any)
	if details == nil {
		return nil
	}
	out := map[string]any{}
	if rows, ok := details["attachments"].([]any); ok && len(rows) > 0 {
		attachments := []any{}
		for _, raw := range rows {
			a, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			row := map[string]any{}
			if s, ok := a["mimeType"].(string); ok {
				row["mimeType"] = s
			}
			if s, ok := a["path"].(string); ok {
				row["path"] = s
			}
			if s, ok := a["data"].(string); ok {
				padding := uint64(0)
				if strings.HasSuffix(s, "==") {
					padding = 2
				} else if strings.HasSuffix(s, "=") {
					padding = 1
				}
				decodedLength := uint64(len(s)) * 3 / 4
				if padding > decodedLength {
					decodedLength = 0
				} else {
					decodedLength -= padding
				}
				row["bytes"] = decodedLength
			}
			attachments = append(attachments, row)
		}
		if len(attachments) > 0 {
			out["attachments"] = attachments
		}
	}
	if diffs, ok := details["diffs"].([]any); ok {
		out["diffCount"] = uint64(len(diffs))
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
