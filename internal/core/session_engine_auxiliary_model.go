package core

import (
	"fmt"
	"os"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

// AuxiliaryModelContext identifies the settings and model-registry roots.
type AuxiliaryModelContext struct{ Cwd, AgentDir string }

// ResolvedAuxiliaryModel is a summarizer target with the credential and headers used on its requests.
type ResolvedAuxiliaryModel struct {
	Model   types.Model
	APIKey  *string
	Headers map[string]string
}

type auxiliaryCatalog struct {
	models    []types.Model
	providers map[string]ProviderConfig
}

func readAuxiliaryCatalog(context AuxiliaryModelContext) auxiliaryCatalog {
	catalog := auxiliaryCatalog{models: append([]types.Model(nil), Catalog().Models()...), providers: map[string]ProviderConfig{}}
	content, err := os.ReadFile(context.AgentDir + string(os.PathSeparator) + "models.json")
	if err != nil {
		return catalog
	}
	config, err := ParseModelsConfig(string(content))
	if err != nil {
		return catalog
	}
	catalog.providers = config.Providers
	for provider, definition := range config.Providers {
		for _, configured := range definition.Models {
			api := definition.API
			if configured.API != nil {
				api = configured.API
			}
			if api == nil {
				continue
			}
			baseURL := definition.BaseURL
			if configured.BaseURL != nil {
				baseURL = configured.BaseURL
			}
			if baseURL == nil {
				continue
			}
			name := configured.ID
			if configured.Name != nil {
				name = *configured.Name
			}
			model := types.Model{ID: configured.ID, Name: name, Api: *api, Provider: provider, BaseURL: *baseURL, Input: make([]types.ModelInput, 0, len(configured.Input)), Headers: mergeAuxiliaryHeaders(definition.Headers, configured.Headers)}
			if configured.Reasoning != nil {
				model.Reasoning = *configured.Reasoning
			}
			for _, input := range configured.Input {
				model.Input = append(model.Input, types.ModelInput(input))
			}
			if configured.ContextWindow != nil {
				model.ContextWindow = *configured.ContextWindow
			}
			if configured.MaxTokens != nil {
				model.MaxTokens = *configured.MaxTokens
				model.MaxTokensExplicit = true
			}
			if configured.Cost != nil {
				if configured.Cost.Input != nil {
					model.Cost.Input = types.JsNumber(*configured.Cost.Input)
				}
				if configured.Cost.Output != nil {
					model.Cost.Output = types.JsNumber(*configured.Cost.Output)
				}
				if configured.Cost.CacheRead != nil {
					model.Cost.CacheRead = types.JsNumber(*configured.Cost.CacheRead)
				}
				if configured.Cost.CacheWrite != nil {
					model.Cost.CacheWrite = types.JsNumber(*configured.Cost.CacheWrite)
				}
			}
			catalog.models = append(catalog.models, model)
		}
	}
	return catalog
}

func mergeAuxiliaryHeaders(providerHeaders, modelHeaders map[string]string) map[string]string {
	if len(providerHeaders)+len(modelHeaders) == 0 {
		return nil
	}
	merged := make(map[string]string, len(providerHeaders)+len(modelHeaders))
	for key, value := range providerHeaders {
		merged[key] = value
	}
	for key, value := range modelHeaders {
		merged[key] = value
	}
	return merged
}

func auxiliaryHeaders(model types.Model, providers map[string]ProviderConfig) map[string]string {
	return mergeAuxiliaryHeaders(providers[model.Provider].Headers, model.Headers)
}

// SessionFallbackWithHeaders resolves the original model's provider headers while retaining the session key.
func SessionFallbackWithHeaders(context AuxiliaryModelContext, sessionModel types.Model, sessionAPIKey *string) ResolvedAuxiliaryModel {
	catalog := readAuxiliaryCatalog(context)
	return ResolvedAuxiliaryModel{Model: sessionModel, APIKey: sessionAPIKey, Headers: auxiliaryHeaders(sessionModel, catalog.providers)}
}

func warnAuxiliaryFallback(selector, purpose string) {
	fmt.Fprintf(os.Stderr, "Warning: auxiliaryModel %q unusable for %s; using the session model.\n", selector, purpose)
}

// ResolveAuxiliaryModel routes one background summarizer pass, applying the configured model allowlist,
// authenticated catalog filter, merged provider headers, and minimum known context-window requirement.
func ResolveAuxiliaryModel(context AuxiliaryModelContext, purpose string, sessionModel types.Model, sessionAPIKey *string, requiredContextTokens *uint64) ResolvedAuxiliaryModel {
	fallback := func() ResolvedAuxiliaryModel { return SessionFallbackWithHeaders(context, sessionModel, sessionAPIKey) }
	settings := NewSettingsManager(NewFileSettingsStorage(context.Cwd, context.AgentDir))
	selectorValue := settings.GetAuxiliaryModel()
	if selectorValue == nil {
		return fallback()
	}
	selector := strings.ToLower(strings.TrimSpace(*selectorValue))
	if selector == "" {
		return fallback()
	}
	if strings.ToLower(sessionModel.Provider+"/"+sessionModel.ID) == selector {
		return fallback()
	}
	if settings.merged.allowedModels != nil && !ModelAllowed(selector, settings.GetAllowedModels()) {
		warnAuxiliaryFallback(selector, purpose)
		return fallback()
	}
	storage := NewFileAuthStorage(context.AgentDir, NewProviderOAuth())
	catalog := readAuxiliaryCatalog(context)
	var selected *types.Model
	for i := range catalog.models {
		model := &catalog.models[i]
		if strings.ToLower(model.Provider+"/"+model.ID) != selector {
			continue
		}
		selected = model
		break
	}
	if selected == nil {
		warnAuxiliaryFallback(selector, purpose)
		return fallback()
	}
	key := storage.GetAPIKey(selected.Provider)
	if key == nil {
		if configured := catalog.providers[selected.Provider].APIKey; configured != nil && strings.TrimSpace(*configured) != "" {
			key = configured
		}
	}
	if key == nil || strings.TrimSpace(*key) == "" {
		warnAuxiliaryFallback(selector, purpose)
		return fallback()
	}
	if requiredContextTokens != nil && selected.ContextWindow > 0 && selected.ContextWindow < *requiredContextTokens {
		warnAuxiliaryFallback(selector, purpose)
		return fallback()
	}
	model := *selected
	return ResolvedAuxiliaryModel{Model: model, APIKey: key, Headers: auxiliaryHeaders(model, catalog.providers)}
}
