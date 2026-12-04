package core

import (
	"encoding/json"

	"github.com/csmoke66/beehive/internal/types"
)

const (
	SERPER_CREDENTIAL_ID   = "serper"
	SERPER_CREDENTIAL_NAME = "Serper (web search)"
	ECO_CREDENTIAL_ID      = "eco"
	ECO_CREDENTIAL_NAME    = "You.com Eco (web search)"
)

type AuthCredential struct {
	Type          string  `json:"type"`
	Key           string  `json:"key,omitempty"`
	Bearer        string  `json:"bearer,omitempty"`
	Access        string  `json:"access,omitempty"`
	Refresh       *string `json:"refresh,omitempty"`
	Expires       int64   `json:"expires,omitempty"`
	Endpoint      *string `json:"endpoint,omitempty"`
	AccountID     *string `json:"accountId,omitempty"`
	EnterpriseURL *string `json:"enterpriseUrl,omitempty"`
	TokenEndpoint *string `json:"tokenEndpoint,omitempty"`
	ClientID      *string `json:"clientId,omitempty"`
	Resource      *string `json:"resource,omitempty"`
	Issuer        *string `json:"issuer,omitempty"`
	AudienceMode  *string `json:"audienceMode,omitempty"`
}

func (a AuthCredential) CredentialType() string { return a.Type }

type AuthStorageData struct{ types.OrderedObject }

func (a AuthStorageData) Get(provider string) json.RawMessage { return a.Values[provider] }
func (a AuthStorageData) Credential(provider string) (AuthCredential, bool) {
	var v AuthCredential
	err := json.Unmarshal(a.Get(provider), &v)
	return v, err == nil
}
func (a *AuthStorageData) Insert(provider string, credential AuthCredential) {
	v, e := json.Marshal(credential)
	if e == nil {
		a.Set(provider, v)
	}
}
func (a *AuthStorageData) Remove(provider string) {
	delete(a.Values, provider)
	for i, key := range a.OrderedObject.Keys {
		if key == provider {
			a.OrderedObject.Keys = append(a.OrderedObject.Keys[:i], a.OrderedObject.Keys[i+1:]...)
			break
		}
	}
}
func (a AuthStorageData) Keys() []string { return append([]string(nil), a.OrderedObject.Keys...) }

type AuthSource string

const (
	AuthSourceStored            AuthSource = "stored"
	AuthSourceRuntime           AuthSource = "runtime"
	AuthSourceEnvironment       AuthSource = "environment"
	AuthSourceFallback          AuthSource = "fallback"
	AuthSourceModelsJsonKey     AuthSource = "models-json-key"
	AuthSourceModelsJsonCommand AuthSource = "models-json-command"
	AuthSourceStale             AuthSource = "stale"
)

type AuthStatus struct {
	Configured bool        `json:"configured"`
	Source     *AuthSource `json:"source,omitempty"`
	Label      *string     `json:"label,omitempty"`
}
type AuthSourceToken struct {
	Provider            string
	Source              AuthSource
	IdentityFingerprint string
	ValueFingerprint    string
}
