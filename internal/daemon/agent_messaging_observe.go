package daemon

import "strings"

const AgentObservePreviewMaxChars = 400

// MessagePreviewText joins plain text and text blocks, or uses compaction summary text.
func MessagePreviewText(message map[string]any) string {
	switch content := message["content"].(type) {
	case string:
		return content
	case []any:
		var b strings.Builder
		for _, v := range content {
			if block, ok := v.(map[string]any); ok {
				if text, ok := block["text"].(string); ok {
					b.WriteString(text)
				}
			}
		}
		return b.String()
	default:
		if s, ok := message["summary"].(string); ok {
			return s
		}
		return ""
	}
}

// TruncateChars clips at a Unicode code point boundary.
func TruncateChars(text string, maxChars int) string {
	if maxChars < 0 {
		maxChars = 0
	}
	runes := []rune(text)
	if len(runes) <= maxChars {
		return text
	}
	return string(runes[:maxChars])
}
