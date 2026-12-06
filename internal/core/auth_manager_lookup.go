package core

import (
	"encoding/json"
	"log/slog"
	"reflect"
	"strings"
	"sync"
)

type refreshTrigger string

const (
	refreshExpired  refreshTrigger = "expired"
	refreshRejected refreshTrigger = "rejected"
)

var authRefreshFlights sync.Map // provider -> *sync.Mutex

func refreshFlight(provider string) *sync.Mutex {
	value, _ := authRefreshFlights.LoadOrStore(provider, &sync.Mutex{})
	return value.(*sync.Mutex)
}

func (s *AuthStorage) HasAuth(provider string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.availableCandidate(provider, true) != nil
}

func (s *AuthStorage) GetAuthStatus(provider string) AuthStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	hasStale := false
	for _, candidate := range s.authSourceCandidates(provider, true) {
		if s.isStale(provider, candidate) {
			hasStale = true
			continue
		}
		return AuthStatus{Configured: candidate.configured, Source: authSourcePointer(candidate.source), Label: cloneString(candidate.label)}
	}
	if hasStale {
		return AuthStatus{Source: authSourcePointer(AuthSourceStale), Label: authStringPointer("expired")}
	}
	return AuthStatus{}
}

func authSourcePointer(source AuthSource) *AuthSource { return &source }
func cloneString(value *string) *string {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func (s *AuthStorage) GetAPIKey(provider string) *string {
	return s.GetAPIKeyWithSourceToken(provider, true).APIKey
}

func (s *AuthStorage) GetAPIKeyWithSourceToken(provider string, includeFallback bool) AuthApiKeyResult {
	s.mu.Lock()
	if candidate := s.runtimeCandidate(provider); candidate != nil && !s.isStale(provider, *candidate) {
		if value, ok := s.runtime[provider]; ok {
			result := AuthApiKeyResult{APIKey: authStringPointer(value), SourceToken: tokenFor(provider, *candidate), CredentialType: authStringPointer("api_key")}
			s.mu.Unlock()
			return result
		}
	}
	envKey := s.envCredentials.apiKey(provider)
	envCandidate := s.environmentCandidate(provider)
	credential, hasStored := s.data.Credential(provider)
	if hasStored {
		if candidate := s.storedCandidate(provider, nil); candidate != nil && !s.isStale(provider, *candidate) {
			switch credential.Type {
			case "api_key":
				key := credential.Key
				hasStaleRecord := len(s.matchingStale(provider, *candidate)) > 0
				var apiKey *string
				if strings.HasPrefix(key, "!") && hasStaleRecord {
					apiKey = ResolveConfigValueUncached(key)
				} else {
					apiKey = ResolveConfigValue(key)
				}
				resolvedCandidate := *candidate
				if apiKey != nil {
					if resolved := s.storedCandidate(provider, apiKey); resolved != nil {
						resolvedCandidate = *resolved
					}
				} else {
					resolvedCandidate.resolveValueFingerprint = nil
				}
				result := AuthApiKeyResult{APIKey: apiKey, SourceToken: tokenFor(provider, resolvedCandidate), CredentialType: authStringPointer("api_key")}
				s.mu.Unlock()
				return result
			case "oauth":
				if nowEpochMillis() >= credential.Expires {
					s.mu.Unlock()
					refreshed, err := s.refreshOAuth(provider)
					if err != nil {
						result := AuthApiKeyResult{}
						if s.envCredentials.apiKey(provider) == nil {
							if failure, ok := err.(OAuthRefreshFailure); ok {
								result.RefreshFailure = &failure
							}
						}
						return result
					}
					if refreshed == nil {
						return AuthApiKeyResult{}
					}
					s.mu.Lock()
					refreshedCandidate := s.storedCandidate(provider, nil)
					key := s.oauth.APIKeyFor(provider, *refreshed)
					var token *AuthSourceToken
					if refreshedCandidate != nil {
						token = tokenFor(provider, *refreshedCandidate)
					}
					result := AuthApiKeyResult{APIKey: key, SourceToken: token, CredentialType: authStringPointer("oauth")}
					s.mu.Unlock()
					return result
				}
				key := s.oauth.APIKeyFor(provider, credential)
				result := AuthApiKeyResult{APIKey: key, SourceToken: tokenFor(provider, *candidate), CredentialType: authStringPointer("oauth")}
				s.mu.Unlock()
				return result
			case "mcp_static_token":
				result := AuthApiKeyResult{APIKey: authStringPointer(credential.Bearer), SourceToken: tokenFor(provider, *candidate), CredentialType: authStringPointer("mcp_static_token")}
				s.mu.Unlock()
				return result
			}
		}
	}
	if envKey != nil && envCandidate != nil && !s.isStale(provider, *envCandidate) {
		result := AuthApiKeyResult{APIKey: envKey, SourceToken: tokenFor(provider, *envCandidate)}
		s.mu.Unlock()
		return result
	}
	if includeFallback {
		if candidate := s.fallbackCandidate(provider); candidate != nil && !s.isStale(provider, *candidate) {
			var apiKey *string
			if s.fallback != nil {
				apiKey = s.fallback(provider)
			}
			result := AuthApiKeyResult{APIKey: apiKey, SourceToken: tokenFor(provider, *candidate)}
			s.mu.Unlock()
			return result
		}
	}
	s.mu.Unlock()
	return AuthApiKeyResult{}
}

func (s *AuthStorage) GetStoredOAuthAPIKey(provider string) (*string, error) {
	s.mu.Lock()
	credential, ok := s.data.Credential(provider)
	s.mu.Unlock()
	if !ok || credential.Type != "oauth" {
		return nil, nil
	}
	if nowEpochMillis() >= credential.Expires {
		refreshed, err := s.refreshOAuth(provider)
		if err != nil {
			return nil, err
		}
		if refreshed == nil {
			return nil, nil
		}
		credential = *refreshed
	}
	return s.oauth.APIKeyFor(provider, credential), nil
}

func (s *AuthStorage) storedUnexpiredCredential(provider string) *AuthCredential {
	s.mu.Lock()
	defer s.mu.Unlock()
	credential, ok := s.data.Credential(provider)
	if !ok || credential.Type != "oauth" || nowEpochMillis() >= credential.Expires {
		return nil
	}
	return &credential
}

func (s *AuthStorage) refreshOAuth(provider string) (*AuthCredential, error) {
	content, err := s.backend.Read()
	if err != nil {
		s.Reload()
		return s.storedUnexpiredCredential(provider), nil
	}
	data, err := ParseStorageData(content)
	if err != nil {
		s.Reload()
		return s.storedUnexpiredCredential(provider), nil
	}
	credential, ok := data.Credential(provider)
	if !ok || credential.Type != "oauth" {
		s.Reload()
		return nil, nil
	}
	if nowEpochMillis() < credential.Expires {
		s.Reload()
		return &credential, nil
	}
	return s.rotateOAuth(provider, credential, refreshExpired)
}

func (s *AuthStorage) RefreshRejectedOAuth(provider string) error {
	s.mu.Lock()
	if _, ok := s.runtime[provider]; ok {
		s.mu.Unlock()
		return nil
	}
	credential, ok := s.data.Credential(provider)
	s.mu.Unlock()
	if !ok || credential.Type != "oauth" {
		return nil
	}
	_, err := s.rotateOAuth(provider, credential, refreshRejected)
	return err
}

func sameAuthCredential(left, right AuthCredential) bool { return reflect.DeepEqual(left, right) }

func (s *AuthStorage) rotateOAuth(provider string, original AuthCredential, trigger refreshTrigger) (*AuthCredential, error) {
	flight := refreshFlight(provider)
	flight.Lock()
	defer flight.Unlock()
	crossProcessLock, err := s.backend.RefreshLock(provider)
	if err != nil {
		s.Reload()
		return s.storedUnexpiredCredential(provider), nil
	}
	if crossProcessLock != nil {
		defer crossProcessLock.Close()
	}
	content, err := s.backend.Read()
	if err != nil {
		s.Reload()
		return s.storedUnexpiredCredential(provider), nil
	}
	data, err := ParseStorageData(content)
	if err != nil {
		s.Reload()
		return s.storedUnexpiredCredential(provider), nil
	}
	current, exists := data.Credential(provider)
	stillOriginal := exists && sameAuthCredential(current, original)
	if exists && !stillOriginal && current.Type == "oauth" && nowEpochMillis() < current.Expires {
		s.Reload()
		return &current, nil
	}
	if !stillOriginal {
		s.Reload()
		return nil, nil
	}
	refreshData := AuthStorageData{}
	refreshData.Insert(provider, original)
	newCredential, err := s.oauth.Refresh(provider, refreshData)
	if err != nil {
		s.Reload()
		if fresh := s.storedUnexpiredCredential(provider); fresh != nil && !sameAuthCredential(*fresh, original) {
			return fresh, nil
		}
		reason := err.Error()
		if original.Type == "oauth" {
			for _, secret := range []*string{authStringPointer(original.Access), original.Refresh} {
				if secret != nil && *secret != "" {
					reason = strings.ReplaceAll(reason, *secret, "[redacted]")
				}
			}
		}
		failure := OAuthRefreshFailure{Provider: provider, Reason: reason}
		slog.Warn("oauth refresh failed", "provider", provider, "trigger", string(trigger), "reason", reason)
		return nil, failure
	}
	var refreshed *AuthCredential
	writeErr := s.backend.WithLock(func(raw *string) (*string, error) {
		currentData, parseErr := ParseStorageData(raw)
		if parseErr != nil {
			return nil, parseErr
		}
		currentCredential, exists := currentData.Credential(provider)
		stillOriginal := exists && sameAuthCredential(currentCredential, original)
		if exists && !stillOriginal && currentCredential.Type == "oauth" && nowEpochMillis() < currentCredential.Expires {
			refreshed = &currentCredential
			return nil, nil
		}
		if !stillOriginal {
			return nil, nil
		}
		currentData.Insert(provider, newCredential)
		encoded, marshalErr := json.MarshalIndent(currentData, "", "  ")
		if marshalErr != nil {
			return nil, marshalErr
		}
		value := string(encoded)
		refreshed = &newCredential
		return &value, nil
	})
	if writeErr != nil {
		s.Reload()
		return s.storedUnexpiredCredential(provider), nil
	}
	s.Reload()
	return refreshed, nil
}

func (s *AuthStorage) MarkAuthStale(provider string) bool {
	s.mu.Lock()
	candidate := s.availableCandidate(provider, true)
	if candidate == nil {
		s.mu.Unlock()
		return false
	}
	token := tokenFor(provider, *candidate)
	s.mu.Unlock()
	if token == nil {
		return false
	}
	return s.MarkAuthSourceStale(*token)
}
func (s *AuthStorage) MarkAuthSourceStale(token AuthSourceToken) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if token.Provider == "" {
		return false
	}
	for _, stale := range s.stale[token.Provider] {
		if stale == token {
			return true
		}
	}
	s.stale[token.Provider] = append(s.stale[token.Provider], token)
	return true
}
func (s *AuthStorage) ClearAuthStale(provider string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.stale, provider)
}
func (s *AuthStorage) clearStaleSource(provider string, source AuthSource) {
	stale := s.stale[provider]
	out := stale[:0]
	for _, token := range stale {
		if token.Source != source {
			out = append(out, token)
		}
	}
	if len(out) == 0 {
		delete(s.stale, provider)
	} else {
		s.stale[provider] = out
	}
}
