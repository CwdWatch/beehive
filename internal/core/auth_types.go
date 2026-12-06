package core

import (
	"encoding/json"
	"fmt"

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

func (a AuthCredential) MarshalJSON() ([]byte, error) {
	switch a.Type {
	case "api_key":
		return json.Marshal(struct {
			Type string `json:"type"`
			Key  string `json:"key"`
		}{a.Type, a.Key})
	case "mcp_static_token":
		return json.Marshal(struct {
			Type     string  `json:"type"`
			Bearer   string  `json:"bearer"`
			Endpoint *string `json:"endpoint,omitempty"`
		}{a.Type, a.Bearer, a.Endpoint})
	case "oauth":
		return json.Marshal(struct {
			Type          string  `json:"type"`
			Access        string  `json:"access"`
			Refresh       *string `json:"refresh"`
			Expires       int64   `json:"expires"`
			AccountID     *string `json:"accountId,omitempty"`
			EnterpriseURL *string `json:"enterpriseUrl,omitempty"`
			Endpoint      *string `json:"endpoint,omitempty"`
			TokenEndpoint *string `json:"tokenEndpoint,omitempty"`
			ClientID      *string `json:"clientId,omitempty"`
			Resource      *string `json:"resource,omitempty"`
			Issuer        *string `json:"issuer,omitempty"`
			AudienceMode  *string `json:"audienceMode,omitempty"`
		}{a.Type, a.Access, a.Refresh, a.Expires, a.AccountID, a.EnterpriseURL, a.Endpoint, a.TokenEndpoint, a.ClientID, a.Resource, a.Issuer, a.AudienceMode})
	default:
		return nil, fmt.Errorf("unknown auth credential type %q", a.Type)
	}
}
func (a *AuthCredential) UnmarshalJSON(data []byte) error {
	// serde matches field names exactly; encoding/json otherwise accepts case variants.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for name := range fields {
		switch name {
		case "type", "key", "bearer", "access", "refresh", "expires", "endpoint", "accountId", "enterpriseUrl", "tokenEndpoint", "clientId", "resource", "issuer", "audienceMode":
		default:
			delete(fields, name)
		}
	}
	var err error
	data, err = json.Marshal(fields)
	if err != nil {
		return err
	}
	var tag struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &tag); err != nil {
		return err
	}
	switch tag.Type {
	case "api_key":
		var raw struct {
			Key *string `json:"key"`
		}
		if err := json.Unmarshal(data, &raw); err != nil {
			return err
		}
		if raw.Key == nil {
			return fmt.Errorf("api_key credential requires key")
		}
		*a = AuthCredential{Type: tag.Type, Key: *raw.Key}
	case "mcp_static_token":
		var raw struct {
			Bearer   *string `json:"bearer"`
			Endpoint *string `json:"endpoint"`
		}
		if err := json.Unmarshal(data, &raw); err != nil {
			return err
		}
		if raw.Bearer == nil {
			return fmt.Errorf("mcp_static_token credential requires bearer")
		}
		*a = AuthCredential{Type: tag.Type, Bearer: *raw.Bearer, Endpoint: raw.Endpoint}
	case "oauth":
		var raw struct {
			Access        *string `json:"access"`
			Refresh       *string `json:"refresh"`
			Expires       *int64  `json:"expires"`
			Endpoint      *string `json:"endpoint"`
			AccountID     *string `json:"accountId"`
			EnterpriseURL *string `json:"enterpriseUrl"`
			TokenEndpoint *string `json:"tokenEndpoint"`
			ClientID      *string `json:"clientId"`
			Resource      *string `json:"resource"`
			Issuer        *string `json:"issuer"`
			AudienceMode  *string `json:"audienceMode"`
		}
		if err := json.Unmarshal(data, &raw); err != nil {
			return err
		}
		if raw.Access == nil || raw.Expires == nil {
			return fmt.Errorf("oauth credential requires access and expires")
		}
		*a = AuthCredential{Type: tag.Type, Access: *raw.Access, Refresh: raw.Refresh, Expires: *raw.Expires, Endpoint: raw.Endpoint, AccountID: raw.AccountID, EnterpriseURL: raw.EnterpriseURL, TokenEndpoint: raw.TokenEndpoint, ClientID: raw.ClientID, Resource: raw.Resource, Issuer: raw.Issuer, AudienceMode: raw.AudienceMode}
	default:
		return fmt.Errorf("unknown auth credential type %q", tag.Type)
	}
	return nil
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
			last := len(a.OrderedObject.Keys) - 1
			a.OrderedObject.Keys[i] = a.OrderedObject.Keys[last]
			a.OrderedObject.Keys = a.OrderedObject.Keys[:last]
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
