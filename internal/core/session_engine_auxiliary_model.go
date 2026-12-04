package core

import (
	"github.com/csmoke66/beehive/internal/types"
	"strings"
)

// AuxiliaryModelContext locates settings and the model registry.
type AuxiliaryModelContext struct{ Cwd, AgentDir string }

// ResolvedAuxiliaryModel is the model, credentials and merged request headers for a summary call.
type ResolvedAuxiliaryModel struct {
	Model   types.Model
	APIKey  *string
	Headers map[string]string
}

// ResolveAuxiliaryModel selects a configured auxiliary model when the caller supplies a searchable catalog.
// Invalid, missing, disallowed, or undersized selections fall back to the session model.
func ResolveAuxiliaryModel(selector, purpose string, sessionModel types.Model, sessionAPIKey *string, models []types.Model, allowed []string, requiredContextTokens *uint64) ResolvedAuxiliaryModel {
	fallback := func() ResolvedAuxiliaryModel {
		return ResolvedAuxiliaryModel{Model: sessionModel, APIKey: sessionAPIKey, Headers: sessionModel.Headers}
	}
	selector = strings.ToLower(strings.TrimSpace(selector))
	if selector == "" || selector == strings.ToLower(sessionModel.Provider+"/"+sessionModel.ID) {
		return fallback()
	}
	if allowed != nil {
		ok := false
		for _, a := range allowed {
			if strings.EqualFold(strings.TrimSpace(a), selector) {
				ok = true
				break
			}
		}
		if !ok {
			auxiliaryFallbackWarning(selector, purpose)
			return fallback()
		}
	}
	for _, model := range models {
		if strings.EqualFold(model.Provider+"/"+model.ID, selector) {
			if requiredContextTokens != nil && model.ContextWindow > 0 && model.ContextWindow < *requiredContextTokens {
				auxiliaryFallbackWarning(selector, purpose)
				return fallback()
			}
			return ResolvedAuxiliaryModel{Model: model, APIKey: model.APIKey, Headers: model.Headers}
		}
	}
	auxiliaryFallbackWarning(selector, purpose)
	return fallback()
}

func auxiliaryFallbackWarning(selector, purpose string) {
	println("Warning: auxiliaryModel \"" + selector + "\" unusable for " + purpose + "; using the session model.")
}
