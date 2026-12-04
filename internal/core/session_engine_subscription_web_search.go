package core

import (
	"encoding/json"
	"fmt"
	"strings"
)

// SubscriptionSearchRequest validates the kernel's web-search query payload.
type SubscriptionSearchRequest struct {
	Query      string
	NumResults uint64
}

// ParseSubscriptionSearchRequest requires a nonempty query and a positive integer result count.
func ParseSubscriptionSearchRequest(data []byte, provider string) (SubscriptionSearchRequest, error) {
	var v struct {
		Query      *string         `json:"query"`
		NumResults json.RawMessage `json:"numResults"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return SubscriptionSearchRequest{}, err
	}
	if v.Query == nil || strings.TrimSpace(*v.Query) == "" {
		return SubscriptionSearchRequest{}, fmt.Errorf("%s web search requires a nonempty query", provider)
	}
	var n uint64
	if len(v.NumResults) == 0 || json.Unmarshal(v.NumResults, &n) != nil || n == 0 {
		return SubscriptionSearchRequest{}, fmt.Errorf("%s web search numResults must be a positive integer", provider)
	}
	return SubscriptionSearchRequest{Query: strings.TrimSpace(*v.Query), NumResults: n}, nil
}
