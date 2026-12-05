package core

import (
	"encoding/json"
	"strings"

	agent "github.com/csmoke66/beehive/internal/agent"
)

const (
	HARNESS_DIGEST_CUSTOM_TYPE               = "harness_digest"
	SESSION_SLASH_COMMAND_RESULT_CUSTOM_TYPE = "session_slash_command_result"
)

type HeadlessPrimary struct {
	Assistant          *agent.AssistantMessage
	SlashCommandResult *HeadlessSlashCommandResult
}
type HeadlessSlashCommandResult struct {
	Content  string
	Success  bool
	Severity *string
}

func (p HeadlessPrimary) StdoutText() *string {
	if p.Assistant != nil {
		var b strings.Builder
		for _, c := range p.Assistant.Content {
			if c.Type == "text" && c.Text != nil {
				b.WriteString(c.Text.Text)
			}
		}
		s := b.String()
		return &s
	}
	if p.SlashCommandResult != nil {
		s := p.SlashCommandResult.Content
		return &s
	}
	return nil
}
func (p HeadlessPrimary) StderrText(exitCode *int) *string {
	if p.Assistant != nil {
		r := p.Assistant.StopReason
		if r == agent.StopReasonError || r == agent.StopReasonAborted {
			*exitCode = 1
			if p.Assistant.ErrorMessage != nil && *p.Assistant.ErrorMessage != "" {
				return p.Assistant.ErrorMessage
			}
			s := "Request " + map[agent.StopReason]string{agent.StopReasonStop: "stop", agent.StopReasonLength: "length", agent.StopReasonToolUse: "tool_use", agent.StopReasonError: "error", agent.StopReasonAborted: "aborted"}[r]
			return &s
		}
	}
	if p.SlashCommandResult != nil && (!p.SlashCommandResult.Success || (p.SlashCommandResult.Severity != nil && *p.SlashCommandResult.Severity == "error")) {
		*exitCode = 1
	}
	return nil
}

type CompactionOutcome struct {
	Content string
	Outcome string
}
type HeadlessTerminalResult struct {
	Primary            *HeadlessPrimary
	CompactionOutcomes []CompactionOutcome
}

func payloadString(m agent.AgentMessage, key string) string {
	if m.Payload == nil {
		return ""
	}
	v, _ := m.Payload[key].(string)
	return v
}
func customType(m agent.AgentMessage) string { return payloadString(m, "customType") }
func customContent(m agent.AgentMessage) string {
	var raw json.RawMessage
	if m.Payload != nil {
		if content, ok := m.Payload["content"]; ok {
			raw, _ = json.Marshal(content)
		}
	}
	if len(raw) == 0 || string(raw) == "null" {
		var row struct {
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(m.Content, &row) == nil {
			raw = row.Content
		}
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	texts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if block.Type == "text" {
			texts = append(texts, block.Text)
		}
	}
	return strings.Join(texts, " ")
}
func SelectHeadlessTerminalResult(messages []agent.AgentMessage) HeadlessTerminalResult {
	out := HeadlessTerminalResult{}
	i := len(messages) - 1
	for i >= 0 {
		m := messages[i]
		if m.RoleName() == "custom" {
			switch customType(m) {
			case COMPACTION_OUTCOME_CUSTOM_TYPE:
				outcome := ""
				if d, ok := m.Payload["details"].(map[string]any); ok {
					outcome, _ = d["outcome"].(string)
				}
				out.CompactionOutcomes = append([]CompactionOutcome{{Content: customContent(m), Outcome: outcome}}, out.CompactionOutcomes...)
				i--
				continue
			case REFINEMENT_OUTCOME_CUSTOM_TYPE, REFINEMENT_NOTICE_CUSTOM_TYPE, HARNESS_DIGEST_CUSTOM_TYPE:
				i--
				continue
			}
			break
		}
		if m.ToolResult != nil || m.RoleName() == "toolResult" {
			i--
			continue
		}
		if a := m.Assistant; a != nil {
			visible, tool := false, false
			for _, c := range a.Content {
				if c.Type == "text" && c.Text != nil && strings.TrimSpace(c.Text.Text) != "" {
					visible = true
				}
				if c.Type == "toolCall" && c.ToolCall != nil {
					tool = true
				}
			}
			if !visible && tool {
				i--
				continue
			}
		}
		break
	}
	if i >= 0 {
		m := messages[i]
		if m.Assistant != nil {
			assistant, ok := JSONRoundTrip[agent.AssistantMessage, agent.AssistantMessage](*m.Assistant)
			if ok {
				out.Primary = &HeadlessPrimary{Assistant: &assistant}
			}
		} else if m.RoleName() == "custom" && customType(m) == SESSION_SLASH_COMMAND_RESULT_CUSTOM_TYPE {
			d, _ := m.Payload["details"].(map[string]any)
			success, _ := d["success"].(bool)
			var sev *string
			if v, ok := d["severity"].(string); ok {
				sev = &v
			}
			out.Primary = &HeadlessPrimary{SlashCommandResult: &HeadlessSlashCommandResult{Content: customContent(m), Success: success, Severity: sev}}
		}
	}
	return out
}
