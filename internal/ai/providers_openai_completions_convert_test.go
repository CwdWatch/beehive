package ai

import "testing"

func TestNormalizeToolCallID(t *testing.T) {
	if got := NormalizeToolCallID("foreign|call:1", "other"); got != "foreign" {
		t.Fatalf("got %q", got)
	}
	if got := NormalizeToolCallID("abcdefghijklmnopqrstuvwxyz0123456789XYZ123456789", "openai"); len(got) != 40 {
		t.Fatalf("expected truncation, got %q", got)
	}
}
func TestMapCompletionsStopReason(t *testing.T) {
	reason, msg := MapCompletionsStopReason("content_filter")
	if reason != CompletionsError || msg != "Provider finish_reason: content_filter" {
		t.Fatalf("got %q %q", reason, msg)
	}
}
