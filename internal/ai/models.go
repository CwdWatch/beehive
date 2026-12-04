package ai

import "github.com/csmoke66/beehive/internal/types"

func CalculateCost(model *Model, usage *Usage, overrides *CostOverrides) {
	usage.Cost = CalculateCostValues(model, usage, overrides)
}

type CostOverrides struct{ CacheWrite *float64 }

func CalculateCostValues(model *Model, usage *Usage, overrides *CostOverrides) UsageCost {
	cw := model.Cost.CacheWrite
	if overrides != nil && overrides.CacheWrite != nil {
		cw = *overrides.CacheWrite
	}
	input := model.Cost.Input / 1e6 * float64(usage.Input)
	output := model.Cost.Output / 1e6 * float64(usage.Output)
	read := model.Cost.CacheRead / 1e6 * float64(usage.CacheRead)
	write := cw / 1e6 * float64(usage.CacheWrite)
	return UsageCost{Input: input, Output: output, CacheRead: read, CacheWrite: write, Total: input + output + read + write}
}

func ClampThinkingLevel(level types.ModelThinkingLevel) types.ModelThinkingLevel {
	switch level {
	case types.ThinkingLevelXhigh, types.ThinkingLevelMax:
		return types.ThinkingLevelHigh
	default:
		return level
	}
}
func GetSupportedThinkingLevels(model *types.Model) []types.ModelThinkingLevel {
	return types.GetSupportedThinkingLevels(model)
}
func SupportsThinking(model *types.Model) bool { return types.SupportsThinking(model) }
func ModelsAreEqual(a, b *types.Model) bool    { return types.ModelsAreEqual(a, b) }
func ThinkingLevelFromStr(value string) *types.ModelThinkingLevel {
	return types.ThinkingLevelFromStr(value)
}
func ThinkingLevelMapFromPairs(pairs []struct {
	Level types.ModelThinkingLevel
	Value *string
}) map[types.ModelThinkingLevel]*string { return types.ThinkingLevelMapFromPairs(pairs) }

var ExtendedThinkingLevels = types.ExtendedThinkingLevels
var SupportedThinkingLevels = types.SupportedThinkingLevels
