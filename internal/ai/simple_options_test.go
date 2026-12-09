package ai

import "testing"

func TestEffectiveRequestMaxTokensOffKeepsBaseBudget(t *testing.T) {
	model := &Model{MaxTokens: 65_536, Api: "openai-completions"}
	if got := EffectiveRequestMaxTokens(model, ThinkingLevelOff); got != RequestMaxTokensCap {
		t.Fatalf("got %d, want %d", got, RequestMaxTokensCap)
	}
}

func TestClampReasoningMatchesThinkingBudgetLevels(t *testing.T) {
	for _, test := range []struct {
		input ModelThinkingLevel
		want  ModelThinkingLevel
	}{
		{ThinkingLevelLow, ThinkingLevelLow},
		{ThinkingLevelXhigh, ThinkingLevelHigh},
		{ThinkingLevelMax, ThinkingLevelHigh},
	} {
		if got := ClampReasoning(test.input); got != test.want {
			t.Errorf("ClampReasoning(%q) = %q, want %q", test.input, got, test.want)
		}
	}
}
