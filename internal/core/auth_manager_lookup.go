package core

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
)

func (s *AuthStorage) HasAuth(provider string) bool {
	return s.GetAPIKeyWithSourceToken(provider, true).APIKey != nil
}
func (s *AuthStorage) GetAuthStatus(provider string) AuthStatus {
	r := s.GetAPIKeyWithSourceToken(provider, true)
	if r.APIKey != nil {
		src := AuthSourceStored
		if r.SourceToken != nil {
			src = r.SourceToken.Source
		}
		return AuthStatus{Configured: true, Source: &src}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.stale[provider]) > 0 {
		src := AuthSourceStale
		label := "expired"
		return AuthStatus{Source: &src, Label: &label}
	}
	return AuthStatus{}
}
func (s *AuthStorage) GetAPIKey(provider string) *string {
	return s.GetAPIKeyWithSourceToken(provider, true).APIKey
}
func (s *AuthStorage) GetAPIKeyWithSourceToken(provider string, includeFallback bool) AuthApiKeyResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.runtime[provider]; ok {
		c := AuthSourceToken{Provider: provider, Source: AuthSourceRuntime, IdentityFingerprint: fingerprint("runtime:" + provider), ValueFingerprint: fingerprint(v)}
		if !s.isStale(c) {
			typ := "api_key"
			return AuthApiKeyResult{APIKey: &v, SourceToken: &c, CredentialType: &typ}
		}
	}
	if cred, ok := s.data.Credential(provider); ok {
		var key *string
		typ := cred.Type
		switch cred.Type {
		case "api_key":
			key = ResolveConfigValue(cred.Key)
		case "oauth":
			key = s.oauth.APIKeyFor(provider, cred)
		case "mcp_static_token":
			key = &cred.Bearer
		}
		if key != nil {
			c := AuthSourceToken{Provider: provider, Source: AuthSourceStored, IdentityFingerprint: fingerprint("stored:" + provider), ValueFingerprint: fingerprint(*key)}
			if !s.isStale(c) {
				src := c
				return AuthApiKeyResult{APIKey: key, SourceToken: &src, CredentialType: &typ}
			}
		}
	}
	envName := strings.ToUpper(strings.NewReplacer("-", "_", ".", "_").Replace(provider)) + "_API_KEY"
	if value, ok := os.LookupEnv(envName); ok && value != "" {
		c := AuthSourceToken{Provider: provider, Source: AuthSourceEnvironment, IdentityFingerprint: fingerprint(envName), ValueFingerprint: fingerprint(value)}
		if !s.isStale(c) {
			typ := "api_key"
			return AuthApiKeyResult{APIKey: &value, SourceToken: &c, CredentialType: &typ}
		}
	}
	if includeFallback && s.fallback != nil {
		if v := s.fallback(provider); v != nil {
			c := AuthSourceToken{Provider: provider, Source: AuthSourceFallback, IdentityFingerprint: fingerprint("fallback:" + provider), ValueFingerprint: fingerprint(*v)}
			if !s.isStale(c) {
				typ := "api_key"
				return AuthApiKeyResult{APIKey: v, SourceToken: &c, CredentialType: &typ}
			}
		}
	}
	return AuthApiKeyResult{}
}
func (s *AuthStorage) isStale(t AuthSourceToken) bool {
	for _, v := range s.stale[t.Provider] {
		if v.Source == t.Source && v.IdentityFingerprint == t.IdentityFingerprint && v.ValueFingerprint == t.ValueFingerprint {
			return true
		}
	}
	return false
}
func (s *AuthStorage) MarkAuthStale(provider string) bool {
	r := s.GetAPIKeyWithSourceToken(provider, true)
	if r.SourceToken == nil {
		return false
	}
	return s.MarkAuthSourceStale(*r.SourceToken)
}
func (s *AuthStorage) MarkAuthSourceStale(t AuthSourceToken) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.Provider == "" {
		return false
	}
	for _, v := range s.stale[t.Provider] {
		if v == t {
			return true
		}
	}
	s.stale[t.Provider] = append(s.stale[t.Provider], t)
	return true
}
func (s *AuthStorage) ClearAuthStale(provider string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.stale, provider)
}
func (s *AuthStorage) clearStaleSource(provider string, source AuthSource) {
	xs := s.stale[provider]
	out := xs[:0]
	for _, x := range xs {
		if x.Source != source {
			out = append(out, x)
		}
	}
	if len(out) == 0 {
		delete(s.stale, provider)
	} else {
		s.stale[provider] = out
	}
}
func fingerprint(s string) string { v := sha256.Sum256([]byte(s)); return hex.EncodeToString(v[:]) }
