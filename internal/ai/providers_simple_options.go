package ai

import (
	"fmt"
	"math"
	"strings"
)

const RequestMaxTokensCap uint64 = 32000
const MinOutputTokens uint64 = 1024

func DefaultRequestMaxTokens(model Model) *uint64 {
	if model.MaxTokens == 0 {
		return nil
	}
	v := model.MaxTokens
	if !model.MaxTokensExplicit && v > RequestMaxTokensCap {
		v = RequestMaxTokensCap
	}
	return &v
}
func buildBaseOptions(model Model, options *SimpleStreamOptions, apiKey *string) StreamOptions {
	base := StreamOptions{}
	if options != nil {
		base = options.Base
	}
	max := base.MaxTokens
	if max == nil {
		max = DefaultRequestMaxTokens(model)
	}
	key := apiKey
	if key == nil || *key == "" {
		key = base.APIKey
	}
	base.MaxTokens = max
	base.APIKey = key
	return base
}
func BuildBaseOptions(model Model, options *SimpleStreamOptions, apiKey *string) StreamOptions {
	return buildBaseOptions(model, options, apiKey)
}
func ClampReasoning(level ModelThinkingLevel) ModelThinkingLevel {
	if level == ThinkingLevelXhigh || level == ThinkingLevelMax {
		return ThinkingLevelHigh
	}
	return level
}
func AdjustMaxTokensForThinking(baseMax, modelMax uint64, level ModelThinkingLevel, custom *ThinkingBudgets) (uint64, uint64, error) {
	defaults := ThinkingBudgets{Minimal: uint64Ptr(1024), Low: uint64Ptr(2048), Medium: uint64Ptr(8192), High: uint64Ptr(16384)}
	b := defaults
	if custom != nil {
		b = ThinkingBudgets{Minimal: firstBudget(custom.Minimal, defaults.Minimal), Low: firstBudget(custom.Low, defaults.Low), Medium: firstBudget(custom.Medium, defaults.Medium), High: firstBudget(custom.High, defaults.High)}
	}
	level = ClampReasoning(level)
	budget := uint64(1024)
	var selected *uint64
	switch level {
	case ThinkingLevelMinimal:
		selected = b.Minimal
	case ThinkingLevelLow:
		selected = b.Low
	case ThinkingLevelMedium:
		selected = b.Medium
	case ThinkingLevelHigh, ThinkingLevelXhigh, ThinkingLevelMax:
		selected = b.High
	case ThinkingLevelOff:
	}
	if selected != nil && *selected > budget {
		budget = *selected
	}
	sum := baseMax
	if math.MaxUint64-sum < budget {
		sum = math.MaxUint64
	} else {
		sum += budget
	}
	if sum > modelMax {
		sum = modelMax
	}
	if sum <= 1024 {
		return 0, 0, fmt.Errorf("Budget-based thinking requires at least 1024 thinking tokens plus room for the response")
	}
	if sum <= budget {
		candidate := uint64(0)
		if sum > MinOutputTokens {
			candidate = sum - MinOutputTokens
		}
		if candidate < 1024 {
			candidate = 1024
		}
		budget = candidate
	}
	return sum, budget, nil
}
func AdjustMaxTokensForThinkingCompat(baseMax, modelMax uint64, level ModelThinkingLevel, custom *ThinkingBudgets) (uint64, uint64) {
	max, budget, err := AdjustMaxTokensForThinking(baseMax, modelMax, level, custom)
	if err != nil {
		return 0, 0
	}
	return max, budget
}
func adjustMaxTokensForThinking(baseMax *uint64, modelMax uint64, level ModelThinkingLevel, custom *ThinkingBudgets) (uint64, uint64, error) {
	if baseMax == nil {
		return 0, 0, fmt.Errorf("base max tokens are missing")
	}
	return AdjustMaxTokensForThinking(*baseMax, modelMax, level, custom)
}
func isAnthropicClaudeModel(m *Model) bool { return isAnthropicClaudeForBudget(m) }

func EffectiveRequestMaxTokens(model *Model, level ModelThinkingLevel) uint64 {
	base := DefaultRequestMaxTokens(*model)
	if base == nil || *base == 0 {
		return 0
	}
	if level == ThinkingLevelOff {
		return *base
	}
	fold := false
	switch model.Api {
	case APIAnthropicMessages:
		fold = !supportsAdaptiveThinking(model.ID)
	case "bedrock":
		fold = isAnthropicClaudeModel(model) && !supportsBedrockAdaptiveThinking(model.ID, &model.Name)
	}
	if !fold {
		return *base
	}
	max, _, err := AdjustMaxTokensForThinking(*base, model.MaxTokens, level, nil)
	if err != nil || max < *base {
		return *base
	}
	return max
}
func firstBudget(a, b *uint64) *uint64 {
	if a != nil {
		return a
	}
	return b
}
func uint64Ptr(v uint64) *uint64 { return &v }

func isAnthropicClaudeForBudget(m *Model) bool {
	id := strings.ToLower(m.ID)
	name := strings.ToLower(m.Name)
	return strings.Contains(id, "anthropic.claude") || strings.Contains(id, "anthropic/claude") || strings.Contains(name, "anthropic.claude") || strings.Contains(name, "anthropic/claude") || strings.Contains(name, "claude")
}
