package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/types"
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

type authEnvCredentialSource interface {
	keyNames(provider string) []string
	apiKey(provider string) *string
	ambientIdentityMaterial(provider string) string
}

type processEnvCredentials struct{}

func (processEnvCredentials) keyNames(provider string) []string { return ai.FindEnvKeys(provider) }
func (processEnvCredentials) apiKey(provider string) *string {
	v := ai.GetEnvAPIKey(provider)
	if v == "" {
		return nil
	}
	return &v
}
func (processEnvCredentials) ambientIdentityMaterial(provider string) string {
	return ambientAuthIdentity(provider)
}

type noEnvCredentials struct{}

func (noEnvCredentials) keyNames(string) []string                       { return nil }
func (noEnvCredentials) apiKey(string) *string                          { return nil }
func (noEnvCredentials) ambientIdentityMaterial(provider string) string { return provider }

type valueFingerprintResolver func() *string
type authSourceCandidate struct {
	source                  AuthSource
	configured              bool
	label                   *string
	identityFingerprint     string
	valueFingerprint        *string
	resolveValueFingerprint valueFingerprintResolver
}
type authCandidateMemo struct {
	key       string
	candidate authSourceCandidate
}

func (c authSourceCandidate) resolvedValueFingerprint() *string {
	if c.valueFingerprint != nil {
		v := *c.valueFingerprint
		return &v
	}
	if c.resolveValueFingerprint != nil {
		return c.resolveValueFingerprint()
	}
	return nil
}

func fingerprint(source AuthSource, material string) string {
	name := map[AuthSource]string{AuthSourceStored: "Stored", AuthSourceRuntime: "Runtime", AuthSourceEnvironment: "Environment", AuthSourceFallback: "Fallback", AuthSourceModelsJsonKey: "ModelsJsonKey", AuthSourceModelsJsonCommand: "ModelsJsonCommand", AuthSourceStale: "Stale"}[source]
	h := sha256.Sum256([]byte(name + "\x00" + material))
	return name + ":" + hex.EncodeToString(h[:])
}

func authSourceLabel(source AuthSource) string {
	return map[AuthSource]string{AuthSourceStored: "Stored", AuthSourceRuntime: "Runtime", AuthSourceEnvironment: "Environment", AuthSourceFallback: "Fallback", AuthSourceModelsJsonKey: "ModelsJsonKey", AuthSourceModelsJsonCommand: "ModelsJsonCommand", AuthSourceStale: "Stale"}[source]
}

func nowEpochMillis() int64                  { return time.Now().UnixMilli() }
func authStringPointer(value string) *string { return &value }

func ambientAuthIdentity(provider string) string {
	env := os.Getenv
	switch provider {
	case "amazon-bedrock":
		if value := env("AWS_PROFILE"); value != "" {
			return "amazon-bedrock:profile:" + value
		}
		if value := env("AWS_ACCESS_KEY_ID"); value != "" {
			return "amazon-bedrock:access-key:" + value + ":" + env("AWS_SECRET_ACCESS_KEY") + ":" + env("AWS_SESSION_TOKEN")
		}
		if value := env("AWS_BEARER_TOKEN_BEDROCK"); value != "" {
			return "amazon-bedrock:bearer:" + value
		}
		for _, entry := range [][2]string{{"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "ecs-relative"}, {"AWS_CONTAINER_CREDENTIALS_FULL_URI", "ecs-full"}, {"AWS_WEB_IDENTITY_TOKEN_FILE", "web-identity"}} {
			if value := env(entry[0]); value != "" {
				return "amazon-bedrock:" + entry[1] + ":" + value
			}
		}
	case "google-vertex":
		project := env("GOOGLE_CLOUD_PROJECT")
		if project == "" {
			project = env("GCLOUD_PROJECT")
		}
		credentials := env("GOOGLE_APPLICATION_CREDENTIALS")
		if credentials == "" {
			credentials = "application-default"
		}
		return "google-vertex:" + project + ":" + env("GOOGLE_CLOUD_LOCATION") + ":" + credentials
	}
	return provider
}

type AuthStorage struct {
	mu             sync.Mutex
	backend        AuthStorageBackend
	oauth          OAuthIntegration
	data           AuthStorageData
	runtime        map[string]string
	stale          map[string][]AuthSourceToken
	fallback       AuthFallbackResolver
	envCredentials authEnvCredentialSource
	candidateMemos map[string]authCandidateMemo
	loadError      string
	errors         []string
}

func NewFileAuthStorage(agentDir string, oauth OAuthIntegration) *AuthStorage {
	if oauth == nil {
		oauth = NewProviderOAuth()
	}
	return NewAuthStorage(NewFileAuthStorageBackend(filepath.Join(agentDir, "auth.json")), oauth)
}
func NewInMemoryAuthStorage(data AuthStorageData, oauth OAuthIntegration) *AuthStorage {
	b := &InMemoryAuthStorageBackend{}
	if encoded, err := json.MarshalIndent(data, "", "  "); err == nil {
		value := string(encoded)
		b.value = &value
	}
	return NewAuthStorage(b, oauth)
}

func NewInMemoryAuthStorageWithoutEnv(data AuthStorageData, oauth OAuthIntegration) *AuthStorage {
	s := NewInMemoryAuthStorage(data, oauth)
	s.envCredentials = noEnvCredentials{}
	return s
}
func NewAuthStorage(backend AuthStorageBackend, oauth OAuthIntegration) *AuthStorage {
	if oauth == nil {
		oauth = NoOAuth{}
	}
	s := &AuthStorage{backend: backend, oauth: oauth, data: AuthStorageData{OrderedObject: types.NewOrderedObject()}, runtime: map[string]string{}, stale: map[string][]AuthSourceToken{}, envCredentials: processEnvCredentials{}, candidateMemos: map[string]authCandidateMemo{}}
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
func (s *AuthStorage) storedValueMaterial(credential AuthCredential) *string {
	switch credential.Type {
	case "api_key":
		if strings.HasPrefix(credential.Key, "!") {
			resolved := ResolveConfigValueUncached(credential.Key)
			if resolved == nil {
				return nil
			}
			v := "api_key:command:" + credential.Key + "\x00" + *resolved
			return &v
		}
		resolved := ResolveConfigValue(credential.Key)
		value := ""
		if resolved != nil {
			value = *resolved
		}
		v := "api_key:" + credential.Key + "\x00" + value
		return &v
	case "oauth":
		apiKey := s.oauth.APIKeyFor("", credential)
		if apiKey == nil {
			v := credential.Access
			apiKey = &v
		}
		refresh := ""
		if credential.Refresh != nil {
			refresh = *credential.Refresh
		}
		v := fmt.Sprintf("oauth:%s\x00%s\x00%d", *apiKey, refresh, credential.Expires)
		return &v
	case "mcp_static_token":
		v := "mcp_static_token:" + credential.Bearer
		return &v
	default:
		return nil
	}
}

func (s *AuthStorage) reuseAuthSourceCandidate(source AuthSource, provider, key string, build func() authSourceCandidate) authSourceCandidate {
	slot := authSourceLabel(source) + ":" + provider
	if s.candidateMemos == nil {
		s.candidateMemos = map[string]authCandidateMemo{}
	}
	if memo, ok := s.candidateMemos[slot]; ok && memo.key == key {
		return memo.candidate
	}
	candidate := build()
	s.candidateMemos[slot] = authCandidateMemo{key: key, candidate: candidate}
	return candidate
}

func (s *AuthStorage) runtimeCandidate(provider string) *authSourceCandidate {
	value, ok := s.runtime[provider]
	if !ok {
		return nil
	}
	candidate := s.reuseAuthSourceCandidate(AuthSourceRuntime, provider, value, func() authSourceCandidate {
		v := fingerprint(AuthSourceRuntime, "value:runtime-override\x00"+value)
		return authSourceCandidate{source: AuthSourceRuntime, configured: true, identityFingerprint: fingerprint(AuthSourceRuntime, "identity:runtime-override"), valueFingerprint: &v}
	})
	return &candidate
}

func (s *AuthStorage) storedCandidate(provider string, resolvedCommandValue *string) *authSourceCandidate {
	credential, ok := s.data.Credential(provider)
	if !ok {
		return nil
	}
	var commandKey *string
	if credential.Type == "api_key" && strings.HasPrefix(credential.Key, "!") {
		key := credential.Key
		commandKey = &key
	}
	var commandIdentity *string
	if commandKey != nil {
		value := "api_key:command:" + *commandKey
		commandIdentity = &value
	}
	var resolvedMaterial *string
	if commandIdentity != nil && resolvedCommandValue != nil {
		value := *commandIdentity + "\x00" + *resolvedCommandValue
		resolvedMaterial = &value
	}
	valueMaterial := resolvedMaterial
	if commandIdentity == nil {
		valueMaterial = s.storedValueMaterial(credential)
	}
	identityHalf := "value-lazy"
	if valueMaterial != nil {
		identityHalf = *valueMaterial
	} else if commandIdentity != nil {
		identityHalf = *commandIdentity
	}
	memoKey := "identity:auth.json\x00" + identityHalf
	var lazy valueFingerprintResolver
	if commandKey != nil && resolvedCommandValue == nil {
		key := *commandKey
		lazy = func() *string {
			resolved := ResolveConfigValueUncached(key)
			if resolved == nil {
				return nil
			}
			v := fingerprint(AuthSourceStored, "value:auth.json\x00api_key:command:"+key+"\x00"+*resolved)
			return &v
		}
	}
	candidate := s.reuseAuthSourceCandidate(AuthSourceStored, provider, memoKey, func() authSourceCandidate {
		var value *string
		if valueMaterial != nil {
			v := fingerprint(AuthSourceStored, "value:auth.json\x00"+*valueMaterial)
			value = &v
		}
		return authSourceCandidate{source: AuthSourceStored, configured: true, identityFingerprint: fingerprint(AuthSourceStored, "identity:auth.json"), valueFingerprint: value, resolveValueFingerprint: lazy}
	})
	return &candidate
}

func (s *AuthStorage) environmentCandidate(provider string) *authSourceCandidate {
	keys := s.envCredentials.keyNames(provider)
	apiKey := s.envCredentials.apiKey(provider)
	if apiKey == nil {
		return nil
	}
	label := "ambient credentials"
	identityMaterial := s.envCredentials.ambientIdentityMaterial(provider)
	if len(keys) > 0 {
		label = keys[0]
		identityMaterial = keys[0]
	}
	memoKey := identityMaterial + "\x00" + *apiKey
	candidate := s.reuseAuthSourceCandidate(AuthSourceEnvironment, provider, memoKey, func() authSourceCandidate {
		l := label
		return authSourceCandidate{source: AuthSourceEnvironment, configured: false, label: &l, identityFingerprint: fingerprint(AuthSourceEnvironment, "identity:"+identityMaterial), valueFingerprint: authStringPointer(fingerprint(AuthSourceEnvironment, "value:"+identityMaterial+"\x00"+*apiKey))}
	})
	return &candidate
}

func (s *AuthStorage) fallbackCandidate(provider string) *authSourceCandidate {
	if s.fallback == nil {
		return nil
	}
	apiKey := s.fallback(provider)
	if apiKey == nil {
		return nil
	}
	key := *apiKey
	candidate := s.reuseAuthSourceCandidate(AuthSourceFallback, provider, key, func() authSourceCandidate {
		label := "custom provider config"
		return authSourceCandidate{source: AuthSourceFallback, configured: false, label: &label, identityFingerprint: fingerprint(AuthSourceFallback, "identity:"+provider), valueFingerprint: authStringPointer(fingerprint(AuthSourceFallback, "value:"+provider+"\x00"+key))}
	})
	return &candidate
}

func (s *AuthStorage) authSourceCandidates(provider string, includeFallback bool) []authSourceCandidate {
	candidates := make([]authSourceCandidate, 0, 4)
	for _, candidate := range []*authSourceCandidate{s.runtimeCandidate(provider), s.storedCandidate(provider, nil), s.environmentCandidate(provider)} {
		if candidate != nil {
			candidates = append(candidates, *candidate)
		}
	}
	if includeFallback {
		if candidate := s.fallbackCandidate(provider); candidate != nil {
			candidates = append(candidates, *candidate)
		}
	}
	return candidates
}

func (s *AuthStorage) matchingStale(provider string, candidate authSourceCandidate) []AuthSourceToken {
	matched := []AuthSourceToken{}
	for _, token := range s.stale[provider] {
		if token.Source == candidate.source && token.IdentityFingerprint == candidate.identityFingerprint {
			matched = append(matched, token)
		}
	}
	return matched
}
func (s *AuthStorage) isStale(provider string, candidate authSourceCandidate) bool {
	matching := s.matchingStale(provider, candidate)
	if len(matching) == 0 {
		return false
	}
	value := candidate.resolvedValueFingerprint()
	if value == nil {
		return false
	}
	for _, token := range matching {
		if token.ValueFingerprint == *value {
			return true
		}
	}
	return false
}
func (s *AuthStorage) availableCandidate(provider string, includeFallback bool) *authSourceCandidate {
	for _, candidate := range s.authSourceCandidates(provider, includeFallback) {
		if !s.isStale(provider, candidate) {
			return &candidate
		}
	}
	return nil
}
func tokenFor(provider string, candidate authSourceCandidate) *AuthSourceToken {
	value := candidate.resolvedValueFingerprint()
	if value == nil {
		return nil
	}
	return &AuthSourceToken{Provider: provider, Source: candidate.source, IdentityFingerprint: candidate.identityFingerprint, ValueFingerprint: *value}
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
		// encoding/json escapes HTML and Unicode line separators even inside custom
		// JSON marshalers. serde_json writes them literally; preserve escaped backslashes.
		var output strings.Builder
		for i := 0; i < len(b); i++ {
			if b[i] == '\\' && i+1 < len(b) {
				if i+6 <= len(b) {
					switch string(b[i : i+6]) {
					case `\u003c`:
						output.WriteByte('<')
						i += 5
						continue
					case `\u003e`:
						output.WriteByte('>')
						i += 5
						continue
					case `\u0026`:
						output.WriteByte('&')
						i += 5
						continue
					case `\u2028`:
						output.WriteRune('\u2028')
						i += 5
						continue
					case `\u2029`:
						output.WriteRune('\u2029')
						i += 5
						continue
					}
				}
				output.WriteByte(b[i])
				i++
			}
			output.WriteByte(b[i])
		}
		v := output.String()
		return &v, nil
	})
	if err != nil {
		s.errors = appendBoundedError(s.errors, err.Error())
		return
	}
	s.reloadLocked()
}
func (s *AuthStorage) reloadLocked() {
	v, err := s.backend.Read()
	if err == nil {
		var data AuthStorageData
		data, err = ParseStorageData(v)
		if err == nil {
			s.data = data
			s.loadError = ""
			return
		}
	}
	s.loadError = err.Error()
	s.errors = appendBoundedError(s.errors, err.Error())
}

func (s *AuthStorage) RefreshOAuth(provider string) error {
	_, err := s.refreshOAuth(provider)
	return err
}
