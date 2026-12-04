package core

import (
	"encoding/json"
	agent "github.com/csmoke66/beehive/internal/agent"
	"strings"
)

const (
	CompactionOutcomeCustomType         = "compaction_outcome"
	HarnessDigestCustomType             = "harness_digest"
	RefinementOutcomeCustomType         = "refinement_outcome"
	RefinementNoticeCustomType          = "refinement_notice"
	SessionSlashCommandResultCustomType = "session_slash_command_result"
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
	if s := payloadString(m, "content"); s != "" {
		return s
	}
	var c map[string]any
	if b, ok := m.Payload["content"]; ok {
		raw, _ := json.Marshal(b)
		_ = json.Unmarshal(raw, &c)
		if s, ok := c["text"].(string); ok {
			return s
		}
	}
	return ""
}
func SelectHeadlessTerminalResult(messages []agent.AgentMessage) HeadlessTerminalResult {
	out := HeadlessTerminalResult{}
	i := len(messages) - 1
	for i >= 0 {
		m := messages[i]
		if m.RoleName() == "custom" {
			switch customType(m) {
			case CompactionOutcomeCustomType:
				outcome := ""
				if d, ok := m.Payload["details"].(map[string]any); ok {
					outcome, _ = d["outcome"].(string)
				}
				out.CompactionOutcomes = append([]CompactionOutcome{{Content: customContent(m), Outcome: outcome}}, out.CompactionOutcomes...)
				i--
				continue
			case RefinementOutcomeCustomType, RefinementNoticeCustomType, HarnessDigestCustomType:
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
			out.Primary = &HeadlessPrimary{Assistant: m.Assistant}
		} else if m.RoleName() == "custom" && customType(m) == SessionSlashCommandResultCustomType {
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
