package core

import (
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

func TestFinishAttemptCombinesSplitUsageCosts(t *testing.T) {
	history := SummarySlice{Summary: "history", Usage: &types.Usage{Input: 1, Output: 2, CacheRead: 3, CacheWrite: 4, TotalTokens: 10, Cost: types.UsageCost{Input: 1, Output: 2, CacheRead: 3, CacheWrite: 4, Total: 10}}}
	prefix := SummarySlice{Summary: "prefix", Usage: &types.Usage{Input: 5, Output: 6, CacheRead: 7, CacheWrite: 8, TotalTokens: 26, Cost: types.UsageCost{Input: 5, Output: 6, CacheRead: 7, CacheWrite: 8, Total: 26}}}
	want := types.Usage{Input: 6, Output: 8, CacheRead: 10, CacheWrite: 12, TotalTokens: 36, Cost: types.UsageCost{Input: 6, Output: 8, CacheRead: 10, CacheWrite: 12, Total: 36}}
	got := FinishAttempt(CompactionAttempt{}, CompactOptions{}, history, &prefix, nil)
	if got.Result.Usage == nil || *got.Result.Usage != want || got.Entry.Usage == nil || *got.Entry.Usage != want {
		t.Fatalf("combined usage: result=%+v entry=%+v, want %+v", got.Result.Usage, got.Entry.Usage, want)
	}
}

func TestSummarizerRequestTokensCountsSeparatorsBetweenTextBlocks(t *testing.T) {
	request := []AgentMessage{{Role: "user", User: &agent.UserMessage{Content: []any{
		map[string]any{"type": "text", "text": "ab"},
		map[string]any{"type": "image", "data": "ignored"},
		map[string]any{"type": "text", "text": "cd"},
	}}}}
	if got := SummarizerRequestTokens(request); got != 2 {
		t.Fatalf("tokens = %d, want 2 for Rust text projection %q", got, "ab cd")
	}
}
