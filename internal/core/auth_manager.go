package core

import (
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
	"path/filepath"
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

func NewFileAuthStorage(agentDir string, oauth OAuthIntegration) *AuthStorage {
	if oauth == nil {
		oauth = NewProviderOAuth()
	}
	return NewAuthStorage(NewFileAuthStorageBackend(filepath.Join(agentDir, "auth.json")), oauth)
}
func NewInMemoryAuthStorage(data AuthStorageData, oauth OAuthIntegration) *AuthStorage {
	b := &InMemoryAuthStorageBackend{}
	if encoded, err := json.Marshal(data); err == nil {
		value := string(encoded)
		b.value = &value
	}
	return NewAuthStorage(b, oauth)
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
func (s *AuthStorage) GetAll() AuthStorageData {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneAuthStorageData(s.data)
}
func cloneAuthStorageData(data AuthStorageData) AuthStorageData {
	b, err := json.Marshal(data)
	if err != nil {
		return AuthStorageData{}
	}
	var clone AuthStorageData
	if json.Unmarshal(b, &clone) != nil {
		return AuthStorageData{}
	}
	return clone
}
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
		b, e := json.MarshalIndent(next, "", "  ")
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

var authRefreshFlights sync.Map // provider -> *sync.Mutex

func (s *AuthStorage) RefreshOAuth(provider string) error {
	flightValue, _ := authRefreshFlights.LoadOrStore(provider, &sync.Mutex{})
	flight := flightValue.(*sync.Mutex)
	flight.Lock()
	defer flight.Unlock()
	s.mu.Lock()
	data := cloneAuthStorageData(s.data)
	oauth := s.oauth
	s.mu.Unlock()
	credential, err := oauth.Refresh(provider, data)
	if err != nil {
		return OAuthRefreshFailure{Provider: provider, Reason: err.Error()}
	}
	s.Set(provider, credential)
	return nil
}
