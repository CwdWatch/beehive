// Package provider_status gathers account details for stored provider logins.
package provider_status

import (
	"encoding/base64"
	"encoding/json"
	"strings"
)

type LoginKind string

const (
	LoginOAuth  LoginKind = "oauth"
	LoginAPIKey LoginKind = "apiKey"
)

type ProviderState string

const (
	StateOK         ProviderState = "ok"
	StateUnverified ProviderState = "unverified"
	StateExpired    ProviderState = "expired"
	StateError      ProviderState = "error"
)

type UsageWindow struct {
	UsedPercent float64 `json:"usedPercent"`
	ResetsAt    *string `json:"resetsAt"`
}
type Balance struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
}
type Detail struct {
	Label string `json:"label"`
	Value string `json:"value"`
}
type ProviderStatus struct {
	ID                 string        `json:"id"`
	Login              LoginKind     `json:"login"`
	State              ProviderState `json:"state"`
	Message            *string       `json:"message"`
	Account            *string       `json:"account"`
	Plan               *string       `json:"plan"`
	FiveHour           *UsageWindow  `json:"fiveHour"`
	Weekly             *UsageWindow  `json:"weekly"`
	Balance            *Balance      `json:"balance"`
	ModelCount         int           `json:"modelCount"`
	DaybreakBlueModels []string      `json:"daybreakBlueModels"`
	Details            []Detail      `json:"details"`
}
type TokenClaims struct {
	Email *string
	Plan  *string
}

func TokenClaimsFromJWT(token string) TokenClaims {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return TokenClaims{}
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return TokenClaims{}
	}
	var claims map[string]any
	if json.Unmarshal(payload, &claims) != nil {
		return TokenClaims{}
	}
	return TokenClaims{Email: text(claims, "https://api.openai.com/profile", "email"), Plan: text(claims, "https://api.openai.com/auth", "chatgpt_plan_type")}
}
