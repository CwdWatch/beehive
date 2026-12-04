package core

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"

	"github.com/csmoke66/beehive/internal/ai"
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
	envNames := ai.FindEnvKeys(provider)
	value := ai.GetEnvAPIKey(provider)
	if value != "" {
		identity := strings.Join(envNames, ":")
		if identity == "" {
			identity = ambientAuthIdentity(provider)
		}
		c := AuthSourceToken{Provider: provider, Source: AuthSourceEnvironment, IdentityFingerprint: fingerprint(identity), ValueFingerprint: fingerprint(value)}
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

func ambientAuthIdentity(provider string) string {
	env := func(k string) string { return os.Getenv(k) }
	switch provider {
	case "amazon-bedrock":
		if v := env("AWS_PROFILE"); v != "" {
			return "amazon-bedrock:profile:" + v
		}
		if v := env("AWS_ACCESS_KEY_ID"); v != "" {
			return "amazon-bedrock:access-key:" + v + ":" + env("AWS_SECRET_ACCESS_KEY") + ":" + env("AWS_SESSION_TOKEN")
		}
		if v := env("AWS_BEARER_TOKEN_BEDROCK"); v != "" {
			return "amazon-bedrock:bearer:" + v
		}
		for _, entry := range [][2]string{{"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "ecs-relative"}, {"AWS_CONTAINER_CREDENTIALS_FULL_URI", "ecs-full"}, {"AWS_WEB_IDENTITY_TOKEN_FILE", "web-identity"}} {
			if v := env(entry[0]); v != "" {
				return "amazon-bedrock:" + entry[1] + ":" + v
			}
		}
	case "google-vertex":
		project := env("GOOGLE_CLOUD_PROJECT")
		if project == "" {
			project = env("GCLOUD_PROJECT")
		}
		cred := env("GOOGLE_APPLICATION_CREDENTIALS")
		if cred == "" {
			cred = "application-default"
		}
		return "google-vertex:" + project + ":" + env("GOOGLE_CLOUD_LOCATION") + ":" + cred
	}
	return provider
}
