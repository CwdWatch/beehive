package core

import "github.com/csmoke66/beehive/internal/types"

// ModelUsageCustomType is the custom transcript entry for a billed model call.
const ModelUsageCustomType = "model_usage"

// ModelUsage records a billed model call outside the agent loop.
type ModelUsage struct {
	Source   string          `json:"source"`
	Provider string          `json:"provider"`
	ModelID  string          `json:"modelId"`
	Usage    ModelTokenUsage `json:"usage"`
}

// ModelTokenUsage is the provider-reported token accounting for a call.
type ModelTokenUsage struct {
	InputTokens  uint64          `json:"input"`
	OutputTokens uint64          `json:"output"`
	CacheRead    uint64          `json:"cacheRead"`
	CacheWrite   uint64          `json:"cacheWrite"`
	TotalTokens  uint64          `json:"totalTokens"`
	Cost         types.UsageCost `json:"cost"`
}

// NewModelUsage omits calls that billed no tokens.
func NewModelUsage(source, provider, modelID string, usage ModelTokenUsage) *ModelUsage {
	if usage.TotalTokens == 0 {
		return nil
	}
	return &ModelUsage{Source: source, Provider: provider, ModelID: modelID, Usage: usage}
}
