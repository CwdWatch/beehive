package ai

import "testing"

func TestMistralStreamStopAndUTF16Truncation(t *testing.T) {
	reason := "tool_calls"
	if got := mapMistralChatStopReason(&reason); got != StopReasonToolUse {
		t.Fatal(got)
	}
	if got := truncateMistralErrorText("a😀bc", 2); got != "a... [truncated 2 chars]" {
		t.Fatal(got)
	}
}
