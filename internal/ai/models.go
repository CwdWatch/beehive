package ai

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
