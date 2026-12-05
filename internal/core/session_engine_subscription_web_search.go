package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/ai"
)

type subscriptionSearchProvider uint8

const (
	subscriptionSearchChatGPT subscriptionSearchProvider = iota
	subscriptionSearchClaude
)

const subscriptionSearchTimeout = 60 * time.Second

// SubscriptionSearchRequest validates the kernel's web-search query payload.
type SubscriptionSearchRequest struct {
	Query      string
	NumResults uint64
}

// ParseSubscriptionSearchRequest requires a nonempty query and a positive integer result count.
func ParseSubscriptionSearchRequest(data []byte, provider string) (SubscriptionSearchRequest, error) {
	var value map[string]json.RawMessage
	if err := json.Unmarshal(data, &value); err != nil {
		return SubscriptionSearchRequest{}, err
	}
	var query string
	if err := json.Unmarshal(value["query"], &query); err != nil || strings.TrimSpace(query) == "" {
		return SubscriptionSearchRequest{}, fmt.Errorf("%s web search requires a nonempty query", provider)
	}
	var numResults uint64
	if len(value["numResults"]) == 0 || json.Unmarshal(value["numResults"], &numResults) != nil || numResults == 0 {
		return SubscriptionSearchRequest{}, fmt.Errorf("%s web search numResults must be a positive integer", provider)
	}
	return SubscriptionSearchRequest{Query: strings.TrimSpace(query), NumResults: numResults}, nil
}

func (provider subscriptionSearchProvider) auth() (string, string) {
	switch provider {
	case subscriptionSearchChatGPT:
		return OPENAI_CODEX_PROVIDER_ID, "ChatGPT"
	case subscriptionSearchClaude:
		return ANTHROPIC_PROVIDER_ID, "Claude"
	default:
		panic("unknown subscription search provider")
	}
}

func (provider subscriptionSearchProvider) search(ctx context.Context, token, query string, numResults uint64) (string, error) {
	switch provider {
	case subscriptionSearchChatGPT:
		return ai.SearchChatGPTWeb(ctx, token, query, numResults)
	case subscriptionSearchClaude:
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return ai.SearchClaudeWeb(token, query, numResults)
	default:
		panic("unknown subscription search provider")
	}
}

func registerSubscriptionWebSearch(handlers *HostRequestHandlers, agentDir string) {
	for _, entry := range []struct {
		request  string
		provider subscriptionSearchProvider
	}{
		{request: "chatgpt_web_search", provider: subscriptionSearchChatGPT},
		{request: "claude_web_search", provider: subscriptionSearchClaude},
	} {
		entry := entry
		handlers.Register(entry.request, func(payload HostRequestPayload) (json.RawMessage, error) {
			_, name := entry.provider.auth()
			request, err := ParseSubscriptionSearchRequest(payload.Data, name)
			if err != nil {
				return nil, err
			}
			ctx, cancel := context.WithTimeout(context.Background(), subscriptionSearchTimeout)
			defer cancel()
			result := make(chan struct {
				text string
				err  error
			}, 1)
			go func() {
				token, err := loadSubscriptionSearchToken(agentDir, entry.provider)
				if err == nil {
					var text string
					text, err = entry.provider.search(ctx, token, request.Query, request.NumResults)
					if err == nil {
						result <- struct {
							text string
							err  error
						}{text: text}
						return
					}
				}
				result <- struct {
					text string
					err  error
				}{err: err}
			}()
			select {
			case outcome := <-result:
				if outcome.err != nil {
					return nil, outcome.err
				}
				return json.Marshal(map[string]string{"text": outcome.text})
			case <-ctx.Done():
				return nil, fmt.Errorf("%s web search timed out", name)
			}
		})
	}
}

func loadSubscriptionSearchToken(agentDir string, provider subscriptionSearchProvider) (string, error) {
	providerID, name := provider.auth()
	auth := NewFileAuthStorage(agentDir, nil)
	if auth.LoadError() != nil {
		return "", fmt.Errorf("Unable to read the %s login", name)
	}
	token, err := auth.GetStoredOAuthAPIKey(providerID)
	if err != nil {
		return "", fmt.Errorf("Unable to refresh the %s login", name)
	}
	if token == nil || strings.TrimSpace(*token) == "" {
		return "", fmt.Errorf("%s web search requires a %s login", name, name)
	}
	return *token, nil
}
