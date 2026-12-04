package ai

import "strings"

type CompletionsStopReason string

const (
	CompletionsStop    CompletionsStopReason = "stop"
	CompletionsLength  CompletionsStopReason = "length"
	CompletionsToolUse CompletionsStopReason = "toolUse"
	CompletionsError   CompletionsStopReason = "error"
)

func NormalizeToolCallID(id, provider string) string {
	if strings.Contains(id, "|") {
		parts := strings.SplitN(id, "|", 2)
		var b strings.Builder
		for _, r := range parts[0] {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
				b.WriteRune(r)
			} else {
				b.WriteByte('_')
			}
			if b.Len() >= 40 {
				break
			}
		}
		return b.String()
	}
	if provider == "openai" {
		runes := []rune(id)
		if len(runes) > 40 {
			return string(runes[:40])
		}
	}
	return id
}
func MapCompletionsStopReason(reason string) (CompletionsStopReason, string) {
	switch reason {
	case "stop", "end":
		return CompletionsStop, ""
	case "length":
		return CompletionsLength, ""
	case "function_call", "tool_calls":
		return CompletionsToolUse, ""
	default:
		return CompletionsError, "Provider finish_reason: " + reason
	}
}
