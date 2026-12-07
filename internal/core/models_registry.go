package core

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/types"
)

// ProviderRequestConfig holds request-auth settings from models.json.
type ProviderRequestConfig struct {
	APIKey     *string
	Headers    map[string]string
	AuthHeader *bool
}

// SetModelSelectionError describes a refused model switch.
type SetModelSelectionError struct {
	Provider        string
	ModelID         string
	Unauthenticated bool
}

func (e *SetModelSelectionError) Error() string {
	if e.Unauthenticated {
		return fmt.Sprintf("Provider %q is not signed in. Sign in to the provider (the TUI's /login command), then set the model again.", e.Provider)
	}
	return fmt.Sprintf("Model not found: %s/%s", e.Provider, e.ModelID)
}

// UnauthenticatedProvider returns the provider that needs sign-in, if any.
func (e *SetModelSelectionError) UnauthenticatedProvider() *string {
	if !e.Unauthenticated {
		return nil
	}
	return &e.Provider
}

// ModelRegistry owns registered models and their provider-auth availability.
type ModelRegistry struct {
	mu                     sync.RWMutex
	models                 []types.Model
	authenticated          map[string]bool
	auth                   *AuthStorage
	providerRequestConfigs map[string]ProviderRequestConfig
	xaiModelSources        map[string]types.Model
	modelsPath             *string
	loadError              *string
}

func NewModelRegistry(models []types.Model, authenticatedProviders []string) *ModelRegistry {
	r := &ModelRegistry{
		models: cloneModels(models), authenticated: map[string]bool{},
		providerRequestConfigs: map[string]ProviderRequestConfig{}, xaiModelSources: map[string]types.Model{},
	}
	for _, provider := range authenticatedProviders {
		r.authenticated[provider] = true
	}
	return r
}

// NewModelRegistryWithAuth binds credential lookups to the registry.
func NewModelRegistryWithAuth(models []types.Model, auth *AuthStorage) *ModelRegistry {
	registry := NewModelRegistry(models, nil)
	registry.auth = auth
	registry.applySubscriptionModelAdaptations()
	return registry
}

// NewInMemoryModelRegistry builds a registry from the compiled model catalog.
func NewInMemoryModelRegistry(auth *AuthStorage) *ModelRegistry {
	return NewModelRegistryWithAuth(Catalog().Models(), auth)
}

// NewFileModelRegistry builds a registry from the compiled catalog and models.json.
func NewFileModelRegistry(auth *AuthStorage, path string) *ModelRegistry {
	registry := NewModelRegistryWithAuth(nil, auth)
	registry.modelsPath = &path
	registry.Refresh()
	return registry
}

func cloneModels(models []types.Model) []types.Model {
	cloned := make([]types.Model, len(models))
	for i := range models {
		cloned[i] = cloneModel(models[i])
	}
	return cloned
}

func cloneProviderRequestConfig(config ProviderRequestConfig) ProviderRequestConfig {
	if config.APIKey != nil {
		value := *config.APIKey
		config.APIKey = &value
	}
	if config.Headers != nil {
		headers := make(map[string]string, len(config.Headers))
		for key, value := range config.Headers {
			headers[key] = value
		}
		config.Headers = headers
	}
	if config.AuthHeader != nil {
		value := *config.AuthHeader
		config.AuthHeader = &value
	}
	return config
}

func (r *ModelRegistry) GetAll() []types.Model {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return cloneModels(r.models)
}

// GetAvailable returns models whose provider has usable configured auth.
func (r *ModelRegistry) GetAvailable() []types.Model {
	models := r.GetAll()
	availability := make(map[string]bool)
	available := []types.Model{}
	for i := range models {
		provider := models[i].Provider
		configured, ok := availability[provider]
		if !ok {
			configured = r.hasConfiguredProviderAuth(provider)
			availability[provider] = configured
		}
		if configured {
			available = append(available, models[i])
		}
	}
	return available
}

// GetRlmSearchableModels omits providers whose auth is stale or expired.
func (r *ModelRegistry) GetRlmSearchableModels() []types.Model {
	available := r.GetAvailable()
	searchableByProvider := make(map[string]bool)
	var searchable []types.Model
	for i := range available {
		provider := available[i].Provider
		allowed, ok := searchableByProvider[provider]
		if !ok {
			status := r.GetProviderAuthStatus(provider)
			allowed = (status.Source == nil || *status.Source != AuthSourceStale) && (status.Label == nil || *status.Label != "expired")
			searchableByProvider[provider] = allowed
		}
		if allowed {
			searchable = append(searchable, available[i])
		}
	}
	return searchable
}

func (r *ModelRegistry) HasConfiguredAuth(model *types.Model) bool {
	if model == nil {
		return false
	}
	return r.hasConfiguredProviderAuth(model.Provider)
}

func (r *ModelRegistry) hasConfiguredProviderAuth(provider string) bool {
	r.mu.RLock()
	static := r.authenticated[provider]
	auth := r.auth
	config, hasConfig := r.providerRequestConfigs[provider]
	r.mu.RUnlock()
	if provider == PluginProvider || static {
		return true
	}
	if auth != nil && auth.HasAuth(provider) {
		return true
	}
	if !hasConfig {
		return false
	}
	if config.Headers != nil || config.AuthHeader != nil {
		return true
	}
	return config.APIKey != nil && ResolveConfigValue(*config.APIKey) != nil
}

func (r *ModelRegistry) GetProviderAuthStatus(provider string) AuthStatus {
	r.mu.RLock()
	auth := r.auth
	r.mu.RUnlock()
	if auth == nil {
		return AuthStatus{}
	}
	return auth.GetAuthStatus(provider)
}

func (r *ModelRegistry) ResolveSetModelSelection(provider, modelID string) (*types.Model, error) {
	for _, model := range r.GetAvailable() {
		if model.Provider == provider && model.ID == modelID {
			return &model, nil
		}
	}
	var registered *types.Model
	for _, model := range r.GetAll() {
		if model.Provider == provider && model.ID == modelID {
			registered = &model
			break
		}
	}
	if registered == nil {
		return nil, &SetModelSelectionError{Provider: provider, ModelID: modelID}
	}
	if status := r.GetProviderAuthStatus(provider); status.Source != nil && *status.Source == AuthSourceStale {
		return registered, nil
	}
	if !r.HasConfiguredAuth(registered) {
		return nil, &SetModelSelectionError{Provider: provider, Unauthenticated: true}
	}
	return nil, &SetModelSelectionError{Provider: provider, ModelID: modelID}
}

func (r *ModelRegistry) SetConfiguredAuth(provider string, configured bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.authenticated[provider] = configured
}

// SetProviderRequestConfig updates provider-specific request-auth settings.
func (r *ModelRegistry) SetProviderRequestConfig(provider string, config ProviderRequestConfig) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if config.APIKey == nil && config.Headers == nil && config.AuthHeader == nil {
		delete(r.providerRequestConfigs, provider)
		return
	}
	r.providerRequestConfigs[provider] = cloneProviderRequestConfig(config)
}

func (r *ModelRegistry) SetLoadError(message *string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if message == nil {
		r.loadError = nil
		return
	}
	value := *message
	r.loadError = &value
}

func (r *ModelRegistry) GetError() *string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.loadError == nil {
		return nil
	}
	value := *r.loadError
	return &value
}

func (r *ModelRegistry) ReplaceModels(models []types.Model) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.models = cloneModels(models)
}

// Refresh reloads auth state and rebuilds the catalog when models.json is configured.
func (r *ModelRegistry) Refresh() {
	r.mu.RLock()
	auth := r.auth
	path := r.modelsPath
	if path != nil {
		value := *path
		path = &value
	}
	r.mu.RUnlock()
	if auth != nil {
		auth.Reload()
	}
	if path == nil {
		r.applySubscriptionModelAdaptations()
		return
	}

	var custom CustomModelsResult
	var loadError *string
	content, err := os.ReadFile(*path)
	if err != nil {
		if !os.IsNotExist(err) {
			message := fmt.Sprintf("Failed to load models.json\n\nFile: %s", *path)
			loadError = &message
		}
	} else {
		custom = LoadCustomModels(string(content), func(provider string) bool {
			return len(ai.GetModels(provider)) > 0
		}, func(provider string) (string, string, bool) {
			models := ai.GetModels(provider)
			if len(models) == 0 {
				return "", "", false
			}
			return models[0].Api, models[0].BaseURL, true
		})
		if custom.Error != nil {
			message := *custom.Error
			if !strings.Contains(message, "models.json") {
				message += fmt.Sprintf("\n\nFile: %s", *path)
			}
			loadError = &message
		}
	}

	models := Catalog().Models()
	if custom.Error == nil {
		for i := range models {
			if override, ok := custom.ProviderOverrides[models[i].Provider]; ok {
				if override.BaseURL != nil {
					models[i].BaseURL = *override.BaseURL
				}
				if override.Compat != nil {
					models[i].Compat = MergeCompat(models[i].Compat, override.Compat)
				}
			}
			if overrides := custom.ModelOverrides[models[i].Provider]; overrides != nil {
				if override, ok := overrides[models[i].ID]; ok {
					models[i] = ApplyModelOverride(&models[i], &override)
				}
			}
		}
		for _, customModel := range custom.Models {
			customModel = cloneModel(customModel)
			found := false
			for i := range models {
				if models[i].Provider == customModel.Provider && models[i].ID == customModel.ID {
					models[i] = customModel
					found = true
					break
				}
			}
			if !found {
				models = append(models, customModel)
			}
		}
	}

	providerConfigs := make(map[string]ProviderRequestConfig, len(custom.ProviderRequestConfigs))
	for provider, config := range custom.ProviderRequestConfigs {
		providerConfigs[provider] = cloneProviderRequestConfig(config)
	}
	r.mu.Lock()
	r.models = models
	r.providerRequestConfigs = providerConfigs
	r.xaiModelSources = make(map[string]types.Model)
	r.loadError = loadError
	r.mu.Unlock()
	r.applySubscriptionModelAdaptations()
}

func (r *ModelRegistry) applySubscriptionModelAdaptations() {
	r.mu.RLock()
	models := cloneModels(r.models)
	auth := r.auth
	sources := make(map[string]types.Model, len(r.xaiModelSources))
	for id, model := range r.xaiModelSources {
		sources[id] = cloneModel(model)
	}
	r.mu.RUnlock()

	var copilotCredential *AuthCredential
	xaiSubscriptionServing := false
	if auth != nil {
		if credential, ok := auth.GetAll().Credential(GITHUB_COPILOT_PROVIDER_ID); ok && credential.Type == "oauth" {
			copilotCredential = &credential
		}
		if credential, ok := auth.GetAll().Credential(XAI_PROVIDER_ID); ok && credential.Type == "oauth" {
			status := auth.GetAuthStatus(XAI_PROVIDER_ID)
			xaiSubscriptionServing = status.Source != nil && *status.Source == AuthSourceStored
		}
	}

	newSources := make(map[string]types.Model)
	for i := range models {
		if models[i].Provider == XAI_PROVIDER_ID {
			source, ok := sources[models[i].ID]
			if !ok {
				source = cloneModel(models[i])
			}
			newSources[models[i].ID] = cloneModel(source)
			models[i] = source
			if xaiSubscriptionServing {
				models[i] = xaiSubscriptionModel(source)
			}
		}
		if models[i].Provider == GITHUB_COPILOT_PROVIDER_ID && copilotCredential != nil {
			models[i].BaseURL = githubCopilotBaseURL(copilotCredential.Access, copilotCredential.EnterpriseURL)
		}
	}

	r.mu.Lock()
	r.models = models
	r.xaiModelSources = newSources
	r.mu.Unlock()
}

func xaiSubscriptionModel(model types.Model) types.Model {
	adapted := cloneModel(model)
	adapted.Api = "openai-responses"
	adapted.BaseURL = "https://api.x.ai/v1"
	if adapted.ThinkingLevelMap == nil {
		thinking := make(types.ThinkingLevelMap)
		named := func(value string) *string { return &value }
		switch adapted.ID {
		case "grok-4.3":
			thinking[types.ThinkingLevelOff] = named("none")
			thinking[types.ThinkingLevelMinimal] = nil
		case "grok-4.5":
			thinking[types.ThinkingLevelOff] = nil
			thinking[types.ThinkingLevelMinimal] = nil
		case "grok-4.6", "grok-4.7":
			thinking[types.ThinkingLevelOff] = nil
			thinking[types.ThinkingLevelMinimal] = nil
			thinking[types.ThinkingLevelXhigh] = named("xhigh")
		default:
			for _, level := range []types.ModelThinkingLevel{
				types.ThinkingLevelOff, types.ThinkingLevelMinimal, types.ThinkingLevelLow,
				types.ThinkingLevelMedium, types.ThinkingLevelHigh, types.ThinkingLevelXhigh,
				types.ThinkingLevelMax,
			} {
				thinking[level] = nil
			}
		}
		adapted.ThinkingLevelMap = thinking
	}
	compat := types.NewOrderedObject()
	compat.Set("supportsLongCacheRetention", json.RawMessage("false"))
	adapted.Compat = &types.ModelCompat{Raw: compat}
	return adapted
}

func githubCopilotBaseURL(token string, enterpriseURL *string) string {
	if start := strings.Index(token, "proxy-ep="); start >= 0 {
		host := strings.SplitN(token[start+len("proxy-ep="):], ";", 2)[0]
		if host != "" {
			if strings.HasPrefix(host, "proxy.") {
				host = "api." + strings.TrimPrefix(host, "proxy.")
			}
			return "https://" + host
		}
	}
	if enterpriseURL != nil {
		return "https://copilot-api." + *enterpriseURL
	}
	return "https://api.individual.githubcopilot.com"
}

// RefreshAvailableModels reloads local state and returns the auth-filtered catalog.
func (r *ModelRegistry) RefreshAvailableModels() []types.Model {
	r.Refresh()
	return r.GetAvailable()
}

// GetAPIKeyAndHeaders resolves the credential and merges model, provider, and call headers.
func (r *ModelRegistry) GetAPIKeyAndHeaders(model *types.Model, requestHeaders map[string]string) ResolvedRequestAuth {
	if model == nil {
		message := "Cannot resolve request auth for a nil model."
		return ResolvedRequestAuth{Error: &message}
	}
	stored := AuthApiKeyResult{}
	r.mu.RLock()
	auth := r.auth
	providerConfig, hasProviderConfig := r.providerRequestConfigs[model.Provider]
	if hasProviderConfig {
		providerConfig = cloneProviderRequestConfig(providerConfig)
	}
	r.mu.RUnlock()
	if auth != nil {
		stored = auth.GetAPIKeyWithSourceToken(model.Provider, false /*includeFallback*/)
	}
	apiKey := stored.APIKey
	if apiKey == nil && hasProviderConfig && providerConfig.APIKey != nil {
		apiKey = ResolveConfigValue(*providerConfig.APIKey)
	}
	if apiKey == nil && stored.RefreshFailure != nil {
		message := stored.RefreshFailure.Error()
		return ResolvedRequestAuth{Error: &message}
	}
	var requestModel *types.Model
	xaiSubscriptionServing := false
	if model.Provider == XAI_PROVIDER_ID {
		if apiKey == nil {
			message := "No usable xAI credential. Use /login and select an xAI entry to sign in again or configure an API key."
			return ResolvedRequestAuth{Error: &message}
		}
		r.mu.RLock()
		configuredModel, ok := r.xaiModelSources[model.ID]
		r.mu.RUnlock()
		if !ok {
			configuredModel = cloneModel(*model)
		}
		if stored.CredentialType != nil && *stored.CredentialType == "oauth" && stored.SourceToken != nil && stored.SourceToken.Source == AuthSourceStored {
			xaiSubscriptionServing = true
			adapted := xaiSubscriptionModel(configuredModel)
			requestModel = &adapted
		} else {
			configuredModel = cloneModel(configuredModel)
			requestModel = &configuredModel
		}
	}
	headers := make(map[string]string)
	for key, value := range model.Headers {
		headers[key] = value
	}
	if hasProviderConfig {
		for key, value := range providerConfig.Headers {
			headers[key] = value
		}
		if providerConfig.AuthHeader != nil && *providerConfig.AuthHeader {
			if apiKey == nil {
				message := fmt.Sprintf("No API key found for %q", model.Provider)
				return ResolvedRequestAuth{Error: &message}
			}
			headers["Authorization"] = "Bearer " + *apiKey
		}
	}
	for key, value := range requestHeaders {
		headers[key] = value
	}
	if xaiSubscriptionServing {
		bearer := "Bearer " + *apiKey
		for name, value := range headers {
			if strings.EqualFold(name, "Authorization") && value != bearer {
				message := "Grok subscription cannot use a custom Authorization header. Remove the header or use /login and select the xAI API-key entry."
				return ResolvedRequestAuth{Error: &message}
			}
		}
	}
	if len(headers) == 0 {
		headers = nil
	}
	return ResolvedRequestAuth{OK: true, APIKey: apiKey, Headers: headers, RequestModel: requestModel}
}
