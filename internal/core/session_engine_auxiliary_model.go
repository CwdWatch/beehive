package core

import (
	"fmt"
	"os"
	"path/filepath"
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

func auxiliaryModelRegistry(context AuxiliaryModelContext) *ModelRegistry {
	return NewFileModelRegistry(NewFileAuthStorage(context.AgentDir, NewProviderOAuth()), filepath.Join(context.AgentDir, "models.json"))
}

// SessionFallbackWithHeaders resolves the original model's request headers while retaining the session key.
func SessionFallbackWithHeaders(context AuxiliaryModelContext, sessionModel types.Model, sessionAPIKey *string) ResolvedAuxiliaryModel {
	registry := auxiliaryModelRegistry(context)
	resolved := registry.GetAPIKeyAndHeaders(&sessionModel, sessionModel.Headers)
	return ResolvedAuxiliaryModel{Model: sessionModel, APIKey: sessionAPIKey, Headers: resolved.Headers}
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
	registry := auxiliaryModelRegistry(context)
	var selected *types.Model
	for _, model := range registry.GetRlmSearchableModels() {
		if strings.ToLower(model.Provider+"/"+model.ID) != selector {
			continue
		}
		selected = &model
		break
	}
	if selected == nil {
		warnAuxiliaryFallback(selector, purpose)
		return fallback()
	}
	resolved := registry.GetAPIKeyAndHeaders(selected, selected.Headers)
	if !resolved.OK {
		warnAuxiliaryFallback(selector, purpose)
		return fallback()
	}
	if requiredContextTokens != nil && selected.ContextWindow > 0 && selected.ContextWindow < *requiredContextTokens {
		warnAuxiliaryFallback(selector, purpose)
		return fallback()
	}
	return ResolvedAuxiliaryModel{Model: *selected, APIKey: resolved.APIKey, Headers: resolved.Headers}
}
