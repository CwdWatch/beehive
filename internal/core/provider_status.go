// Package provider_status gathers account details for stored provider logins.
package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/ai"
)

const (
	providerStatusCacheTTL  = 60 * time.Second
	providerStatusDeadline  = 5 * time.Second
	providerStatusAnthropic = "anthropic"
	providerStatusCodex     = "openai-codex"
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

// ProviderStatusCachePolicy controls whether a cached status snapshot may be reused.
type ProviderStatusCachePolicy uint8

const (
	ProviderStatusUseCache ProviderStatusCachePolicy = iota
	ProviderStatusRefetch
)

type providerStatusCacheEntry struct {
	fetchedAt time.Time
	rows      []ProviderStatus
}

var providerStatusCache = struct {
	sync.Mutex
	entries map[string]providerStatusCacheEntry
}{entries: make(map[string]providerStatusCacheEntry)}

// ProviderStatuses returns the statuses of stored provider logins in auth.json order.
// Provider requests run concurrently, and one provider's error never fails the others.
func ProviderStatuses(agentDir string, policy ProviderStatusCachePolicy) []ProviderStatus {
	if policy == ProviderStatusUseCache {
		providerStatusCache.Lock()
		entry, ok := providerStatusCache.entries[agentDir]
		providerStatusCache.Unlock()
		if ok && time.Since(entry.fetchedAt) < providerStatusCacheTTL {
			return cloneProviderStatuses(entry.rows)
		}
	}
	rows := fetchProviderStatuses(agentDir)
	providerStatusCache.Lock()
	providerStatusCache.entries[agentDir] = providerStatusCacheEntry{fetchedAt: time.Now(), rows: cloneProviderStatuses(rows)}
	providerStatusCache.Unlock()
	return rows
}

func fetchProviderStatuses(agentDir string) []ProviderStatus {
	logins, modelCounts := storedProviderLogins(agentDir)
	rows := make([]ProviderStatus, len(logins))
	usage := NewPlanUsageSource(agentDir)
	var workers sync.WaitGroup
	workers.Add(len(logins))
	for i, login := range logins {
		i, login := i, login
		go func() {
			defer workers.Done()
			status := newProviderStatus(login.id, login.kind)
			status.ModelCount = modelCounts[login.id]
			ctx, cancel := context.WithTimeout(context.Background(), providerStatusDeadline)
			defer cancel()
			done := make(chan ProviderStatus, 1)
			go func() { done <- fillProviderStatus(ctx, status, login, usage) }()
			select {
			case rows[i] = <-done:
			case <-ctx.Done():
				status.fail(StateError, "The provider did not answer in time")
				rows[i] = status
			}
		}()
	}
	workers.Wait()
	return rows
}

type providerStatusLogin struct {
	id     string
	kind   LoginKind
	secret *string
	state  ProviderState
	err    string
}

func storedProviderLogins(agentDir string) ([]providerStatusLogin, map[string]int) {
	auth := NewFileAuthStorage(agentDir, nil)
	registryAuth := NewFileAuthStorage(agentDir, nil)
	registry := NewFileModelRegistry(registryAuth, filepath.Join(agentDir, "models.json"))
	modelCounts := make(map[string]int)
	for _, model := range registry.GetAvailable() {
		modelCounts[model.Provider]++
	}
	data := auth.GetAll()
	logins := make([]providerStatusLogin, 0, len(data.Keys()))
	for _, id := range data.Keys() {
		credential, ok := data.Credential(id)
		if !ok {
			continue
		}
		switch credential.Type {
		case "oauth":
			login := providerStatusLogin{id: id, kind: LoginOAuth, state: StateExpired}
			secret, err := auth.GetStoredOAuthAPIKey(id)
			if err != nil {
				login.err = fmt.Sprintf("The login could not be refreshed: %v", err)
			} else if secret == nil {
				login.err = "Sign in again"
			} else {
				login.secret = secret
			}
			logins = append(logins, login)
		case "api_key":
			secret := auth.GetAPIKey(id)
			login := providerStatusLogin{id: id, kind: LoginAPIKey, secret: secret, state: StateError}
			if secret == nil {
				login.err = "The stored key does not resolve"
			}
			logins = append(logins, login)
		case "mcp_static_token":
			// MCP credentials are connection credentials, not provider logins.
		}
	}
	return logins, modelCounts
}

func newProviderStatus(id string, login LoginKind) ProviderStatus {
	return ProviderStatus{ID: id, Login: login, State: StateOK, Details: []Detail{}}
}

func (s *ProviderStatus) fail(state ProviderState, message string) {
	s.State = state
	s.Message = &message
}

func (s *ProviderStatus) applyPlanUsage(usage *PlanUsage, err error) {
	if err != nil {
		if s.State == StateOK {
			s.fail(StateError, err.Error())
		}
		return
	}
	if usage == nil {
		return
	}
	if usage.FiveHourUsedPercent != nil {
		s.FiveHour = &UsageWindow{UsedPercent: *usage.FiveHourUsedPercent, ResetsAt: usage.FiveHourResetsAt}
	}
	if usage.WeeklyUsedPercent != nil {
		s.Weekly = &UsageWindow{UsedPercent: *usage.WeeklyUsedPercent, ResetsAt: usage.WeeklyResetsAt}
	}
}

func fillProviderStatus(ctx context.Context, status ProviderStatus, login providerStatusLogin, usage *PlanUsageSource) ProviderStatus {
	if login.secret == nil {
		status.fail(login.state, login.err)
		return status
	}
	secret := *login.secret
	switch {
	case login.id == providerStatusAnthropic && login.kind == LoginOAuth:
		profileCh := make(chan struct {
			profile AnthropicProfile
			err     error
		}, 1)
		usageCh := make(chan struct {
			usage *PlanUsage
			err   error
		}, 1)
		go func() {
			body, err := getJSON(ctx, "https://api.anthropic.com/api/oauth/profile", secret, "oauth-2025-04-20")
			if err != nil {
				profileCh <- struct {
					profile AnthropicProfile
					err     error
				}{err: err}
				return
			}
			profileCh <- struct {
				profile AnthropicProfile
				err     error
			}{profile: ParseAnthropicProfile(body)}
		}()
		go func() {
			u, err := usage.Usage(providerStatusAnthropic)
			usageCh <- struct {
				usage *PlanUsage
				err   error
			}{usage: u, err: err}
		}()
		profile, planUsage := <-profileCh, <-usageCh
		if profile.err != nil {
			status.fail(StateError, profile.err.Error())
		} else {
			status.Account, status.Plan = profile.profile.Email, profile.profile.Plan
			status.Details = append(status.Details, profile.profile.Details...)
		}
		status.applyPlanUsage(planUsage.usage, planUsage.err)
	case login.id == providerStatusCodex && login.kind == LoginOAuth:
		claims := TokenClaimsFromJWT(secret)
		status.Account, status.Plan = claims.Email, claims.Plan
		usageCh := make(chan struct {
			usage *PlanUsage
			err   error
		}, 1)
		daybreakCh := make(chan []string, 1)
		go func() {
			u, err := usage.Usage(providerStatusCodex)
			usageCh <- struct {
				usage *PlanUsage
				err   error
			}{usage: u, err: err}
		}()
		go func() { daybreakCh <- ai.CodexDaybreakModelIDs(ctx, secret) }()
		planUsage, daybreak := <-usageCh, <-daybreakCh
		status.DaybreakBlueModels = daybreak
		status.applyPlanUsage(planUsage.usage, planUsage.err)
	case login.kind == LoginOAuth:
		status.State = StateUnverified
	case login.kind == LoginAPIKey:
		account, err := APIKeyAccount(ctx, login.id, secret)
		if err != nil {
			status.fail(StateError, err.Error())
		} else if account == nil {
			status.State = StateUnverified
		} else {
			status.Balance = account.Balance
			status.Details = append(status.Details, account.Details...)
		}
	}
	return status
}

func cloneProviderStatuses(rows []ProviderStatus) []ProviderStatus {
	cloned := make([]ProviderStatus, len(rows))
	for i, row := range rows {
		cloned[i] = row
		cloned[i].Message = cloneString(row.Message)
		cloned[i].Account = cloneString(row.Account)
		cloned[i].Plan = cloneString(row.Plan)
		if row.FiveHour != nil {
			window := *row.FiveHour
			window.ResetsAt = cloneString(row.FiveHour.ResetsAt)
			cloned[i].FiveHour = &window
		}
		if row.Weekly != nil {
			window := *row.Weekly
			window.ResetsAt = cloneString(row.Weekly.ResetsAt)
			cloned[i].Weekly = &window
		}
		if row.Balance != nil {
			balance := *row.Balance
			cloned[i].Balance = &balance
		}
		if row.DaybreakBlueModels != nil {
			cloned[i].DaybreakBlueModels = append([]string{}, row.DaybreakBlueModels...)
		}
		cloned[i].Details = append([]Detail{}, row.Details...)
	}
	return cloned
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
