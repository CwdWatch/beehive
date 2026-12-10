// Package ai provides provider APIs, model registry, and stream operations.
package ai

import (
	"context"
)

type ProviderRegistry struct{}

func (ProviderRegistry) Register(provider Provider, sourceID string) {
	RegisterAPIProvider(provider, sourceID)
}
func (ProviderRegistry) Get(api string) Provider    { return GetAPIProvider(api) }
func (ProviderRegistry) All() []Provider            { return GetAPIProviders() }
func (ProviderRegistry) Unregister(sourceID string) { UnregisterAPIProviders(sourceID) }
func (ProviderRegistry) Clear()                     { ClearAPIProviders() }
func (ProviderRegistry) Reset()                     { ResetAPIProviders() }

func SearchClaudeWeb(token, query string, numResults uint64) (string, error) {
	return searchClaudeWeb(token, query, numResults)
}

func SearchChatGPTWeb(ctx context.Context, token, query string, numResults uint64) (string, error) {
	return searchChatGPTWebAt(ctx, token, query, numResults, DefaultCodexBaseURL)
}

func CloseWebSocketSessions(sessionID *string) {
	CloseWebsocketSessions(sessionID)
}
