package core

import (
	"github.com/csmoke66/beehive/internal/types"
	"sync"
)

// ModelRegistry owns registered models and the provider-auth availability used by resolution.
type ModelRegistry struct {
	mu            sync.RWMutex
	models        []types.Model
	authenticated map[string]bool
}

func NewModelRegistry(models []types.Model, authenticatedProviders []string) *ModelRegistry {
	r := &ModelRegistry{models: append([]types.Model(nil), models...), authenticated: map[string]bool{}}
	for _, p := range authenticatedProviders {
		r.authenticated[p] = true
	}
	return r
}
func (r *ModelRegistry) GetAll() []types.Model {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]types.Model(nil), r.models...)
}
func (r *ModelRegistry) HasConfiguredAuth(model *types.Model) bool {
	if model == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.authenticated[model.Provider]
}
func (r *ModelRegistry) SetConfiguredAuth(provider string, configured bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.authenticated[provider] = configured
}
func (r *ModelRegistry) ReplaceModels(models []types.Model) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.models = append(r.models[:0], models...)
}
