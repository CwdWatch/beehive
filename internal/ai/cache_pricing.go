package ai

import "strings"

type AnthropicCacheDuration string

const (
	AnthropicCacheReadCostMultiplier            = 0.1
	AnthropicFiveMinuteCacheWriteCostMultiplier = 1.25
	AnthropicOneHourCacheWriteCostMultiplier    = 2.0
)

type AnthropicCacheCreationUsage struct {
	Ephemeral5mInputTokens uint64 `json:"ephemeral_5m_input_tokens"`
	Ephemeral1hInputTokens uint64 `json:"ephemeral_1h_input_tokens"`
}

func HasStandardAnthropicCachePricing(model *Model) bool {
	id := strings.ToLower(model.ID)
	if model.Provider != "anthropic" && !strings.HasPrefix(id, "anthropic/") && !strings.HasPrefix(id, "claude-") {
		return false
	}
	cacheWrite := float64(model.Cost.CacheWrite)
	expected := float64(model.Cost.Input) * AnthropicFiveMinuteCacheWriteCostMultiplier
	tolerance := 2.220446049250313e-16
	if cacheWrite > 1 && cacheWrite > tolerance {
		tolerance = cacheWrite * 2.220446049250313e-16
	}
	if expected > 1 && expected*2.220446049250313e-16 > tolerance {
		tolerance = expected * 2.220446049250313e-16
	}
	return abs(cacheWrite-expected) <= tolerance
}
func GetAnthropicCacheCosts(inputCost float64, duration AnthropicCacheDuration) (float64, float64) {
	mult := AnthropicFiveMinuteCacheWriteCostMultiplier
	if duration == "1h" {
		mult = AnthropicOneHourCacheWriteCostMultiplier
	}
	return inputCost * AnthropicCacheReadCostMultiplier, inputCost * mult
}
func GetAnthropicCacheWriteCost(inputCost float64, duration AnthropicCacheDuration, creation *AnthropicCacheCreationUsage) float64 {
	if creation == nil {
		_, v := GetAnthropicCacheCosts(inputCost, duration)
		return v
	}
	five, one := float64(creation.Ephemeral5mInputTokens), float64(creation.Ephemeral1hInputTokens)
	total := five + one
	if total == 0 {
		_, v := GetAnthropicCacheCosts(inputCost, duration)
		return v
	}
	return inputCost * (five*AnthropicFiveMinuteCacheWriteCostMultiplier + one*AnthropicOneHourCacheWriteCostMultiplier) / total
}
func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
