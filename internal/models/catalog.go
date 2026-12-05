package models

import (
	catalogassets "github.com/csmoke66/beehive"
)

// LoadCatalogModels validates a catalog document and applies the client transport pinning rules.
func LoadCatalogModels(asset string, templates PinnedTemplates) ([]Model, bool) {
	catalog, err := ParseModelCatalog([]byte(asset), Reject)
	if err != nil {
		return nil, false
	}
	models, err := PinCatalogModels(catalog.Models, templates)
	if err != nil {
		return nil, false
	}
	return models, true
}

// LoadCompiledCatalogModels loads the embedded, hand-maintained model catalog.
func LoadCompiledCatalogModels(templates PinnedTemplates) ([]Model, bool) {
	return LoadCatalogModels(catalogassets.ModelCatalogJSON, templates)
}

// MCPServiceCatalog returns the embedded service catalog document for the MCP catalog consumer.
func MCPServiceCatalog() string { return catalogassets.MCPServiceCatalogJSON }
