package daemon

import "encoding/json"

// FactoryActivityInput mirrors the session-addressed factory action payload.
type FactoryActivityInput struct {
	Action    string  `json:"action"`
	RunID     *string `json:"runId"`
	SpecID    *string `json:"specId"`
	TimeoutMS *uint64 `json:"timeoutMs"`
}

// ParseFactoryActivityInput validates action and extracts optional run parameters.
func ParseFactoryActivityInput(payload json.RawMessage) (FactoryActivityInput, error) {
	var input FactoryActivityInput
	if err := json.Unmarshal(payload, &input); err != nil {
		return input, err
	}
	if input.Action == "" {
		return input, requiredFieldError("action is required")
	}
	return input, nil
}

// FactoryActivityListsRuns identifies the unscoped graph request.
func FactoryActivityListsRuns(input FactoryActivityInput) bool {
	return input.Action == "graph" && input.RunID == nil && input.SpecID == nil
}

// FactoryActivityFallback is the kernel-less graph response with stored spec count.
func FactoryActivityFallback(input FactoryActivityInput, specCount int) map[string]any {
	result := map[string]any{"runs": []any{}}
	if FactoryActivityListsRuns(input) {
		result["factorySpecs"] = specCount
	}
	return result
}

// AdvertisedFactoryCapabilities removes the optional lane unless enabled.
func AdvertisedFactoryCapabilities(defaults []string, enabled bool) []string {
	out := make([]string, 0, len(defaults))
	for _, capability := range defaults {
		if enabled || capability != "factory_activity" {
			out = append(out, capability)
		}
	}
	return out
}
