// Package ai provides provider APIs, model registry, and stream operations.
package ai

import (
	"context"
)

func SearchClaudeWeb(token, query string, numResults uint64) (string, error) {
	return searchClaudeWeb(token, query, numResults)
}

func SearchChatGPTWeb(ctx context.Context, token, query string, numResults uint64) (string, error) {
	return searchChatGPTWebAt(ctx, token, query, numResults, DefaultCodexBaseURL)
}

func CloseWebSocketSessions(sessionID *string) {
	CloseWebsocketSessions(sessionID)
}
