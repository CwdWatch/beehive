package core

import "github.com/csmoke66/beehive/internal/types"

// FindSessionModel restores only a registered model whose provider is authenticated.
func FindSessionModel(registry *ModelRegistry, provider, modelID string) *types.Model {
	if registry == nil {
		return nil
	}
	models := registry.GetAll()
	for i := range models {
		m := &models[i]
		if m.Provider == provider && m.ID == modelID && registry.HasConfiguredAuth(m) {
			return m
		}
	}
	return nil
}
