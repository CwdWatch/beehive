package ai

import "fmt"

func mapMistralChatStopReason(reason *string) StopReason {
	if reason == nil {
		return StopReasonStop
	}
	switch *reason {
	case "length", "model_length":
		return StopReasonLength
	case "tool_calls":
		return StopReasonToolUse
	case "error":
		return StopReasonError
	default:
		return StopReasonStop
	}
}
func truncateMistralErrorText(text string, maxUTF16 int) string {
	total := 0
	for _, r := range text {
		if r > 0xffff {
			total += 2
		} else {
			total++
		}
	}
	if total <= maxUTF16 {
		return text
	}
	consumed := 0
	end := len(text)
	for i, r := range text {
		if consumed >= maxUTF16 {
			end = i
			break
		}
		width := 1
		if r > 0xffff {
			width = 2
		}
		consumed += width
		if consumed > maxUTF16 {
			end = i
			break
		}
	}
	return fmt.Sprintf("%s... [truncated %d chars]", text[:end], total-maxUTF16)
}
