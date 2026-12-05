package ai

import "testing"

func TestNormalizeAnthropicToolCallID(t *testing.T) {
	if got := normalizeToolCallID("abc:汉"); got != "abc__" {
		t.Fatal(got)
	}
	if got := normalizeToolCallID(" a"); got != "_a" {
		t.Fatal(got)
	}
	if got := normalizeToolCallID("0123456789012345678901234567890123456789012345678901234567890123456789"); len(got) != 64 {
		t.Fatalf("len=%d", len(got))
	}
}
func TestMapAnthropicStopReason(t *testing.T) {
	for reason, want := range map[string]StopReason{"end_turn": StopReasonStop, "pause_turn": StopReasonStop, "stop_sequence": StopReasonStop, "max_tokens": StopReasonLength, "tool_use": StopReasonToolUse, "refusal": StopReasonError, "sensitive": StopReasonError} {
		got, err := mapStopReason(reason)
		if err != nil || got != want {
			t.Fatalf("%s: %v %v", reason, got, err)
		}
	}
	if _, err := mapStopReason("unknown"); err == nil {
		t.Fatal("unknown stop reason accepted")
	}
}
