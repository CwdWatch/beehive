package ai

type ReasoningSummary uint8

const (
	ReasoningSummaryAuto ReasoningSummary = iota
	ReasoningSummaryDetailed
	ReasoningSummaryConcise
)

func (r ReasoningSummary) String() string {
	switch r {
	case ReasoningSummaryAuto:
		return "auto"
	case ReasoningSummaryDetailed:
		return "detailed"
	case ReasoningSummaryConcise:
		return "concise"
	default:
		return ""
	}
}
func GetServiceTierCostMultiplier(modelID string, serviceTier *string) float64 {
	if serviceTier == nil {
		return 1
	}
	switch *serviceTier {
	case "flex":
		return .5
	case "priority":
		if modelID == "gpt-5.5" {
			return 2.5
		}
		return 2
	}
	return 1
}

func ApplyServiceTierPricing(cost map[string]float64, modelID string, serviceTier *string) {
	multiplier := GetServiceTierCostMultiplier(modelID, serviceTier)
	if multiplier == 1 {
		return
	}
	for _, key := range []string{"input", "output", "cache_read", "cache_write"} {
		cost[key] *= multiplier
	}
	cost["total"] = cost["input"] + cost["output"] + cost["cache_read"] + cost["cache_write"]
}
