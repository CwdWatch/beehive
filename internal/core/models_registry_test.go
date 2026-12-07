package core

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestModelRegistryAuthFilteringAndSelection(t *testing.T) {
	model := types.Model{Provider: "registry-test", ID: "model"}
	registry := NewModelRegistry([]types.Model{model}, nil)
	encoded, err := json.Marshal(registry.RefreshAvailableModels())
	if err != nil || string(encoded) != "[]" {
		t.Fatalf("available models without credentials = %s (%v), want []", encoded, err)
	}
	_, err = registry.ResolveSetModelSelection(model.Provider, model.ID)
	var selectionError *SetModelSelectionError
	if !errors.As(err, &selectionError) || !selectionError.Unauthenticated || selectionError.UnauthenticatedProvider() == nil {
		t.Fatalf("expected typed sign-in refusal, got %v", err)
	}

	auth := NewInMemoryAuthStorage(AuthStorageData{OrderedObject: types.NewOrderedObject()}, NoOAuth{})
	auth.SetRuntimeAPIKey(model.Provider, "credential")
	if !auth.MarkAuthStale(model.Provider) {
		t.Fatal("runtime credential was not marked stale")
	}
	registry = NewModelRegistryWithAuth([]types.Model{model}, auth)
	if got := registry.GetAvailable(); len(got) != 0 {
		t.Fatalf("stale credential was treated as available: %+v", got)
	}
	selected, err := registry.ResolveSetModelSelection(model.Provider, model.ID)
	if err != nil || selected == nil || selected.ID != model.ID {
		t.Fatalf("stale provider should retain the model switch: model=%+v err=%v", selected, err)
	}
	if got := registry.GetRlmSearchableModels(); len(got) != 0 {
		t.Fatalf("stale provider was searchable: %+v", got)
	}
}

func TestPluginModelIsAvailableWithoutCredentials(t *testing.T) {
	model := types.Model{Provider: PluginProvider, ID: "router"}
	registry := NewModelRegistry([]types.Model{model}, nil)
	if got := registry.GetRlmSearchableModels(); len(got) != 1 || got[0].ID != model.ID {
		t.Fatalf("plugin model should be searchable without credentials: %+v", got)
	}
	if _, err := registry.ResolveSetModelSelection(model.Provider, model.ID); err != nil {
		t.Fatalf("plugin model should be selectable: %v", err)
	}
}

func TestModelRegistryResolvesAndMergesRequestAuth(t *testing.T) {
	model := types.Model{Provider: "registry-test", ID: "model", Headers: map[string]string{"X-Model": "model"}}
	registry := NewModelRegistry([]types.Model{model}, nil)
	apiKey, authHeader := "key", true
	registry.SetProviderRequestConfig(model.Provider, ProviderRequestConfig{
		APIKey: &apiKey, AuthHeader: &authHeader,
		Headers: map[string]string{"X-Provider": "provider"},
	})
	if got := registry.GetAvailable(); len(got) != 1 {
		t.Fatalf("configured provider auth did not make model available: %+v", got)
	}
	requestHeaders := map[string]string{"X-Call": "call", "X-Model": "call-override"}
	resolved := registry.GetAPIKeyAndHeaders(&model, requestHeaders)
	if !resolved.OK || resolved.APIKey == nil || *resolved.APIKey != apiKey {
		t.Fatalf("request auth did not resolve: %+v", resolved)
	}
	if resolved.Headers["Authorization"] != "Bearer key" || resolved.Headers["X-Provider"] != "provider" || resolved.Headers["X-Model"] != "call-override" || resolved.Headers["X-Call"] != "call" {
		t.Fatalf("request headers were not merged in precedence order: %+v", resolved.Headers)
	}
}

func TestSubscriptionModelAdaptations(t *testing.T) {
	model := types.Model{Provider: XAI_PROVIDER_ID, ID: "grok-4.6"}
	adapted := xaiSubscriptionModel(model)
	if adapted.Api != "openai-responses" || adapted.BaseURL != "https://api.x.ai/v1" {
		t.Fatalf("subscription API was not applied: %+v", adapted)
	}
	if adapted.ThinkingLevelMap[types.ThinkingLevelXhigh] == nil || *adapted.ThinkingLevelMap[types.ThinkingLevelXhigh] != "xhigh" {
		t.Fatalf("subscription thinking map was not applied: %+v", adapted.ThinkingLevelMap)
	}
	if adapted.Compat == nil || string(adapted.Compat.Raw.Values["supportsLongCacheRetention"]) != "false" {
		t.Fatalf("subscription compatibility was not applied: %+v", adapted.Compat)
	}
	if got := githubCopilotBaseURL("token proxy-ep=proxy.enterprise.example;other", nil); got != "https://api.enterprise.example" {
		t.Fatalf("Copilot token endpoint was not resolved: %q", got)
	}
}
