package core

import (
	"fmt"
	"testing"
	"time"
)

type testAuthEnv struct{ key string }

func (e testAuthEnv) keyNames(string) []string {
	if e.key == "" {
		return nil
	}
	return []string{"TEST_AUTH_KEY"}
}
func (e testAuthEnv) apiKey(string) *string {
	if e.key == "" {
		return nil
	}
	return authStringPointer(e.key)
}
func (e testAuthEnv) ambientIdentityMaterial(provider string) string { return provider }

type testAuthOAuth struct {
	refreshes int
	fail      bool
}

func (*testAuthOAuth) APIKeyFor(_ string, credential AuthCredential) *string {
	if credential.Type != "oauth" {
		return nil
	}
	return authStringPointer(credential.Access)
}
func (o *testAuthOAuth) Refresh(provider string, _ AuthStorageData) (AuthCredential, error) {
	o.refreshes++
	if o.fail {
		return AuthCredential{}, fmt.Errorf("invalid access %s", "old-secret")
	}
	return AuthCredential{Type: "oauth", Access: "new-access", Refresh: authStringPointer("new-refresh"), Expires: time.Now().Add(time.Hour).UnixMilli()}, nil
}

type changingEnvOAuth struct {
	store *AuthStorage
}

func (*changingEnvOAuth) APIKeyFor(_ string, credential AuthCredential) *string {
	return authStringPointer(credential.Access)
}
func (o *changingEnvOAuth) Refresh(string, AuthStorageData) (AuthCredential, error) {
	o.store.envCredentials = testAuthEnv{key: "environment"}
	return AuthCredential{}, fmt.Errorf("refresh failed")
}

func TestAuthStoragePersistsUnicodeSeparatorsLikeSerde(t *testing.T) {
	backend := &InMemoryAuthStorageBackend{}
	store := NewAuthStorage(backend, nil)
	store.Set("provider", AuthCredential{Type: "api_key", Key: "before\u2028middle\u2029after\\u2028"})
	got, err := backend.Read()
	if err != nil || got == nil {
		t.Fatalf("read: %v", err)
	}
	want := "{\n  \"provider\": {\n    \"type\": \"api_key\",\n    \"key\": \"before\u2028middle\u2029after\\\\u2028\"\n  }\n}"
	if *got != want {
		t.Fatalf("got %q, want %q", *got, want)
	}
}

func TestFailedOAuthRefreshRechecksEnvironment(t *testing.T) {
	oauth := &changingEnvOAuth{}
	store := NewInMemoryAuthStorageWithoutEnv(AuthStorageData{}, oauth)
	oauth.store = store
	store.Set("provider", AuthCredential{Type: "oauth", Access: "old", Expires: 1})
	result := store.GetAPIKeyWithSourceToken("provider", false)
	if result.RefreshFailure != nil || result.APIKey != nil {
		t.Fatalf("expected environment fallback to suppress refresh failure: %+v", result)
	}
}

func TestAuthResolutionPriorityAndStaleSources(t *testing.T) {
	store := NewInMemoryAuthStorageWithoutEnv(AuthStorageData{}, nil)
	store.envCredentials = testAuthEnv{key: "environment"}
	store.Set("provider", AuthCredential{Type: "api_key", Key: "stored"})
	store.SetFallbackResolver(func(string) *string { return authStringPointer("fallback") })
	store.SetRuntimeAPIKey("provider", "runtime")
	result := store.GetAPIKeyWithSourceToken("provider", true)
	if result.APIKey == nil || *result.APIKey != "runtime" || result.SourceToken == nil || result.SourceToken.Source != AuthSourceRuntime {
		t.Fatalf("runtime source: %+v", result)
	}
	if !store.MarkAuthSourceStale(*result.SourceToken) {
		t.Fatal("runtime source was not marked stale")
	}
	result = store.GetAPIKeyWithSourceToken("provider", true)
	if result.APIKey == nil || *result.APIKey != "stored" || result.SourceToken == nil || result.SourceToken.Source != AuthSourceStored {
		t.Fatalf("stored source: %+v", result)
	}
	if !store.MarkAuthSourceStale(*result.SourceToken) {
		t.Fatal("stored source was not marked stale")
	}
	result = store.GetAPIKeyWithSourceToken("provider", true)
	if result.APIKey == nil || *result.APIKey != "environment" || result.SourceToken == nil || result.SourceToken.Source != AuthSourceEnvironment {
		t.Fatalf("environment source: %+v", result)
	}
	if !store.MarkAuthSourceStale(*result.SourceToken) {
		t.Fatal("environment source was not marked stale")
	}
	result = store.GetAPIKeyWithSourceToken("provider", true)
	if result.APIKey == nil || *result.APIKey != "fallback" || result.SourceToken == nil || result.SourceToken.Source != AuthSourceFallback {
		t.Fatalf("fallback source: %+v", result)
	}
}

func TestExpiredOAuthRefreshPersistsNewCredential(t *testing.T) {
	oauth := &testAuthOAuth{}
	old := AuthCredential{Type: "oauth", Access: "old-access", Refresh: authStringPointer("old-refresh"), Expires: time.Now().Add(-time.Hour).UnixMilli()}
	store := NewInMemoryAuthStorageWithoutEnv(AuthStorageData{}, oauth)
	store.Set("provider", old)
	result := store.GetAPIKeyWithSourceToken("provider", false)
	if result.APIKey == nil || *result.APIKey != "new-access" || result.CredentialType == nil || *result.CredentialType != "oauth" {
		t.Fatalf("refresh result: %+v", result)
	}
	if oauth.refreshes != 1 {
		t.Fatalf("refresh count: %d", oauth.refreshes)
	}
	stored, ok := store.GetAll().Credential("provider")
	if !ok || stored.Access != "new-access" || stored.Refresh == nil || *stored.Refresh != "new-refresh" {
		t.Fatalf("stored credential: %+v, %v", stored, ok)
	}
}

func TestAuthPersistenceUsesLiteralHTMLCharacters(t *testing.T) {
	backend := &InMemoryAuthStorageBackend{}
	store := NewAuthStorage(backend, nil)
	store.Set("provider<&>", AuthCredential{Type: "api_key", Key: `synthetic<&>\u003c`})
	got, err := backend.Read()
	if err != nil || got == nil {
		t.Fatalf("read persisted auth: %v", err)
	}
	want := "{\n  \"provider<&>\": {\n    \"type\": \"api_key\",\n    \"key\": \"synthetic<&>\\\\u003c\"\n  }\n}"
	if *got != want {
		t.Fatalf("persisted auth = %q, want %q", *got, want)
	}
}

func TestFailedOAuthRefreshRedactsSecrets(t *testing.T) {
	oauth := &testAuthOAuth{fail: true}
	old := AuthCredential{Type: "oauth", Access: "old-secret", Refresh: authStringPointer("refresh-secret"), Expires: time.Now().Add(-time.Hour).UnixMilli()}
	store := NewInMemoryAuthStorageWithoutEnv(AuthStorageData{}, oauth)
	store.Set("provider", old)
	result := store.GetAPIKeyWithSourceToken("provider", false)
	if result.RefreshFailure == nil {
		t.Fatal("missing refresh failure")
	}
	if result.RefreshFailure.Reason != "invalid access [redacted]" {
		t.Fatalf("unredacted reason: %q", result.RefreshFailure.Reason)
	}
}
