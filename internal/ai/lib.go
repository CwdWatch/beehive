// Package ai provides provider APIs, model registry, and stream operations.
package ai

import "github.com/csmoke66/beehive/internal/types"

type ProviderRegistry struct{}

func (ProviderRegistry) Register(provider Provider, sourceID string) {
	RegisterAPIProvider(provider, sourceID)
}
func (ProviderRegistry) Get(api string) Provider    { return GetAPIProvider(api) }
func (ProviderRegistry) All() []Provider            { return GetAPIProviders() }
func (ProviderRegistry) Unregister(sourceID string) { UnregisterAPIProviders(sourceID) }
func (ProviderRegistry) Clear()                     { ClearAPIProviders() }
func (ProviderRegistry) Reset()                     { ResetAPIProviders() }
func GetAnthropicCachePricing(model *types.Model) bool {
	return HasStandardAnthropicCachePricing(model)
}
