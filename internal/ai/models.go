package ai

import "github.com/csmoke66/beehive/internal/types"

func CalculateCost(model *Model, usage *Usage, overrides *CostOverrides) {
	usage.Cost = CalculateCostValues(model, usage, overrides)
}

type CostOverrides struct{ CacheWrite *float64 }

func CalculateCostValues(model *Model, usage *Usage, overrides *CostOverrides) UsageCost {
	cw := float64(model.Cost.CacheWrite)
	if overrides != nil && overrides.CacheWrite != nil {
		cw = *overrides.CacheWrite
	}
	input := float64(model.Cost.Input) / 1e6 * float64(usage.Input)
	output := float64(model.Cost.Output) / 1e6 * float64(usage.Output)
	read := float64(model.Cost.CacheRead) / 1e6 * float64(usage.CacheRead)
	write := cw / 1e6 * float64(usage.CacheWrite)
	return UsageCost{Input: types.JsNumber(input), Output: types.JsNumber(output), CacheRead: types.JsNumber(read), CacheWrite: types.JsNumber(write), Total: types.JsNumber(input + output + read + write)}
}

func ClampThinkingLevel(model *types.Model, level types.ModelThinkingLevel) types.ModelThinkingLevel {
	return types.ClampThinkingLevel(model, level)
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
}) map[types.ModelThinkingLevel]*string {
	return types.ThinkingLevelMapFromPairs(pairs)
}

var ExtendedThinkingLevels = types.ExtendedThinkingLevels
var SupportedThinkingLevels = types.SupportedThinkingLevels
