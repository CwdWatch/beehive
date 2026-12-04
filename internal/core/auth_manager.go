package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
	"os"
	"strings"
	"sync"
)

type AuthApiKeyResult struct {
	APIKey         *string
	SourceToken    *AuthSourceToken
	CredentialType *string
	RefreshFailure *OAuthRefreshFailure
}
type OAuthRefreshFailure struct{ Provider, Reason string }

func (e OAuthRefreshFailure) Error() string {
	return fmt.Sprintf("Authentication failed for %q: the stored credential could not be refreshed (%s).\n\nRun /login to update credentials.", e.Provider, e.Reason)
}

type OAuthIntegration interface {
	APIKeyFor(provider string, credential AuthCredential) *string
	Refresh(provider string, data AuthStorageData) (AuthCredential, error)
}
type NoOAuth struct{}

func (NoOAuth) APIKeyFor(_ string, c AuthCredential) *string {
	if c.Type == "oauth" {
		return &c.Access
	}
	return nil
}
func (NoOAuth) Refresh(string, AuthStorageData) (AuthCredential, error) {
	return AuthCredential{}, fmt.Errorf("no OAuth integration is available")
}

type AuthFallbackResolver func(provider string) *string

type AuthStorage struct {
	mu        sync.Mutex
	backend   AuthStorageBackend
	oauth     OAuthIntegration
	data      AuthStorageData
	runtime   map[string]string
	stale     map[string][]AuthSourceToken
	fallback  AuthFallbackResolver
	loadError string
	errors    []string
}

func NewAuthStorage(backend AuthStorageBackend, oauth OAuthIntegration) *AuthStorage {
	if oauth == nil {
		oauth = NoOAuth{}
	}
	s := &AuthStorage{backend: backend, oauth: oauth, data: AuthStorageData{OrderedObject: types.NewOrderedObject()}, runtime: map[string]string{}, stale: map[string][]AuthSourceToken{}}
	s.Reload()
	return s
}
func (s *AuthStorage) Reload() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.backend == nil {
		return
	}
	v, e := s.backend.Read()
	if e != nil {
		s.loadError = e.Error()
		s.errors = appendBoundedError(s.errors, e.Error())
		return
	}
	data, e := ParseStorageData(v)
	if e != nil {
		s.loadError = e.Error()
		s.errors = appendBoundedError(s.errors, e.Error())
		return
	}
	s.data = data
	s.loadError = ""
}
func appendBoundedError(xs []string, v string) []string {
	xs = append(xs, v)
	if len(xs) > 32 {
		xs = append([]string(nil), xs[len(xs)-32:]...)
	}
	return xs
}
func (s *AuthStorage) LoadError() *string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadError == "" {
		return nil
	}
	v := s.loadError
	return &v
}
func (s *AuthStorage) DrainErrors() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.errors
	s.errors = nil
	return v
}
func (s *AuthStorage) SetRuntimeAPIKey(provider, key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearStaleSource(provider, AuthSourceRuntime)
	s.runtime[provider] = key
}
func (s *AuthStorage) RemoveRuntimeAPIKey(provider string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearStaleSource(provider, AuthSourceRuntime)
	delete(s.runtime, provider)
}
func (s *AuthStorage) SetFallbackResolver(f AuthFallbackResolver) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fallback = f
}
func (s *AuthStorage) List() []string { s.mu.Lock(); defer s.mu.Unlock(); return s.data.Keys() }
func (s *AuthStorage) Has(provider string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Get(provider) != nil
}
func (s *AuthStorage) GetAll() AuthStorageData               { s.mu.Lock(); defer s.mu.Unlock(); return s.data }
func (s *AuthStorage) Set(provider string, c AuthCredential) { s.persist(provider, &c) }
func (s *AuthStorage) Remove(provider string)                { s.persist(provider, nil) }
func (s *AuthStorage) Logout(provider string)                { s.Remove(provider) }
func (s *AuthStorage) persist(provider string, c *AuthCredential) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadError != "" || s.backend == nil {
		return
	}
	err := s.backend.WithLock(func(current *string) (*string, error) {
		next, e := ParseStorageData(current)
		if e != nil {
			return nil, e
		}
		if c == nil {
			next.Remove(provider)
		} else {
			next.Insert(provider, *c)
		}
		b, e := json.Marshal(next)
		if e != nil {
			return nil, e
		}
		v := string(b)
		return &v, nil
	})
	if err != nil {
		s.errors = appendBoundedError(s.errors, err.Error())
		return
	}
	s.reloadLocked()
}
func (s *AuthStorage) reloadLocked() {
	v, e := s.backend.Read()
	if e != nil {
		s.loadError = e.Error()
		return
	}
	d, e := ParseStorageData(v)
	if e != nil {
		s.loadError = e.Error()
		return
	}
	s.data = d
	s.loadError = ""
}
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
