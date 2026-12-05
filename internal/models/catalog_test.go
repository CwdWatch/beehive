package models

import "testing"

func TestLoadEmbeddedCatalogDocuments(t *testing.T) {
	models, ok := LoadCompiledCatalogModels(PinnedTemplatesFromCompiled())
	if !ok || len(models) == 0 {
		t.Fatalf("embedded model catalog load: %d models, ok=%v", len(models), ok)
	}
	if MCPServiceCatalog() == "" {
		t.Fatal("embedded MCP service catalog is empty")
	}
}
func TestLoadCatalogModelsReturnsFalseForDamagedDocuments(t *testing.T) {
	for _, asset := range []string{`{"not json`, `{"schemaVersion":2,"models":[]}`, `{"schemaVersion":1,"models":[{"id":"broken"}]}`} {
		if _, ok := LoadCatalogModels(asset, PinnedTemplates{}); ok {
			t.Fatalf("loaded damaged document %q", asset)
		}
	}
}
