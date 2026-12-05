package ai

import "testing"

func TestEffectiveRequestMaxTokensOffKeepsBaseBudget(t *testing.T) {
	model := &Model{MaxTokens: 65_536, Api: "openai-completions"}
	if got := EffectiveRequestMaxTokens(model, ThinkingLevelOff); got != RequestMaxTokensCap {
		t.Fatalf("got %d, want %d", got, RequestMaxTokensCap)
	}
}
