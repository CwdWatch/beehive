package models

import (
	"reflect"
	"testing"
)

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

// Catalog parsing and pinning preserve document order, including across providers.
func TestLoadCatalogModelsPreservesDocumentOrder(t *testing.T) {
	const asset = `{"schemaVersion":1,"models":[
 {"id":"z","name":"Z","api":"openai-completions","provider":"b","baseUrl":"https://b","reasoning":false,"input":["text"],"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0},"contextWindow":10,"maxTokens":1},
 {"id":"drop","name":"Drop","api":"openai-completions","provider":"unknown","baseUrl":"https://unknown","reasoning":false,"input":["text"],"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0},"contextWindow":10,"maxTokens":1},
 {"id":"a","name":"A","api":"openai-completions","provider":"a","baseUrl":"https://a","reasoning":false,"input":["text"],"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0},"contextWindow":10,"maxTokens":1},
 {"id":"b","name":"B","api":"openai-completions","provider":"b","baseUrl":"https://b","reasoning":false,"input":["text"],"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0},"contextWindow":10,"maxTokens":1}
 ]}`
	templates := NewPinnedTemplates([]Model{{Provider: "a", Api: "openai-completions", BaseURL: "https://a"}, {Provider: "b", Api: "openai-completions", BaseURL: "https://b"}})
	models, ok := LoadCatalogModels(asset, templates)
	if !ok {
		t.Fatal("catalog failed to load")
	}
	var got []string
	for _, model := range models {
		got = append(got, model.Provider+"/"+model.ID)
	}
	if want := []string{"b/z", "a/a", "b/b"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}
