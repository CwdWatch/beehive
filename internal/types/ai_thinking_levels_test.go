package types

import "testing"

func TestThinkingLevelIndexPanicsForUnknownValue(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("ThinkingLevelIndex did not reject an unknown value")
		}
	}()
	ThinkingLevelIndex(ModelThinkingLevel("custom"))
}

func TestThinkingLevelsUseMappedAvailabilityAndClampUpThenDown(t *testing.T) {
	text := "none"
	low := "low"
	high := "high"
	model := &Model{
		Reasoning: true,
		ThinkingLevelMap: map[ModelThinkingLevel]*string{
			ThinkingLevelOff:    &text,
			ThinkingLevelLow:    &low,
			ThinkingLevelMedium: nil,
			ThinkingLevelHigh:   &high,
		},
	}
	if got := ClampThinkingLevel(model, ThinkingLevelMedium); got != ThinkingLevelHigh {
		t.Fatalf("medium clamped to %s, want high", got)
	}
	if got := ClampThinkingLevel(model, ThinkingLevelXhigh); got != ThinkingLevelHigh {
		t.Fatalf("xhigh clamped to %s, want high", got)
	}
	allNull := &Model{ThinkingLevelMap: map[ModelThinkingLevel]*string{ThinkingLevelOff: nil}}
	if SupportsThinking(allNull) {
		t.Fatal("all-null map enabled thinking")
	}
	if got := GetSupportedThinkingLevels(allNull); len(got) != 1 || got[0] != ThinkingLevelOff {
		t.Fatalf("supported levels=%v, want [off]", got)
	}
}

func TestThinkingLevelMapFromPairsCopiesValues(t *testing.T) {
	value := "provider-value"
	pairs := []struct {
		Level ModelThinkingLevel
		Value *string
	}{{Level: ThinkingLevelHigh, Value: &value}}
	mapped := ThinkingLevelMapFromPairs(pairs)
	value = "changed"
	if got := mapped[ThinkingLevelHigh]; got == nil || *got != "provider-value" {
		t.Fatalf("mapped value=%v, want independent provider-value", got)
	}
}
