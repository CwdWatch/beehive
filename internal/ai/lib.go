// Package ai provides provider APIs, model pricing, registries, and event-stream helpers.
package ai

import "github.com/csmoke66/beehive/internal/types"

// ProviderRegistry is the process-wide registry facade.
type ProviderRegistry struct{}

func (ProviderRegistry) Register(provider Provider, sourceID string) {
	RegisterAPIProvider(provider, sourceID)
}
func (ProviderRegistry) Get(api string) Provider    { return GetAPIProvider(api) }
func (ProviderRegistry) All() []Provider            { return GetAPIProviders() }
func (ProviderRegistry) Unregister(sourceID string) { UnregisterAPIProviders(sourceID) }
func (ProviderRegistry) Clear()                     { ClearAPIProviders() }

// Export aliases for the shared wire/domain AI types used by providers.
type Model = types.Model
type Context = types.Context
type Usage = types.Usage
type UsageCost = types.UsageCost
type ModelCost = types.ModelCost
type ModelInput = types.ModelInput
type ModelThinkingLevel = types.ModelThinkingLevel
type AssistantContent = types.AssistantContentBlock
type TextContent = types.TextContent
type ToolCall = types.ToolCall
type Message = types.Message

func GetAnthropicCachePricing(model *types.Model) bool {
	return HasStandardAnthropicCachePricing(model)
}
