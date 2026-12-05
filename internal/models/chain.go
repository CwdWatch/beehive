package models

// ModelCatalog is the resolved model list for this process.
type ModelCatalog struct{ models []Model }

// DefaultModelCatalog loads the embedded catalog with compiled transport pinning.
func DefaultModelCatalog() ModelCatalog {
	models, ok := LoadCompiledCatalogModels(PinnedTemplatesFromCompiled())
	if !ok {
		models = CompiledModels()
	}
	return ModelCatalog{models: models}
}

// NewModelCatalogFromDocument loads a catalog document or falls back to the compiled definitions.
func NewModelCatalogFromDocument(document string) ModelCatalog {
	if models, ok := LoadCatalogModels(document, PinnedTemplatesFromCompiled()); ok {
		return ModelCatalog{models: models}
	}
	return ModelCatalog{models: CompiledModels()}
}

// Models returns a deep copy of the resolved models.
func (catalog ModelCatalog) Models() []Model { return cloneModels(catalog.models) }
