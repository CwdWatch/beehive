package models

import "testing"

func TestLoadCatalogModelsPinsTransportsAndExactHeaders(t *testing.T) {
	exactHeaders := map[string]string{"User-Agent": "exact"}
	transportHeaders := map[string]string{"User-Agent": "transport"}
	templates := NewPinnedTemplates([]Model{{ID: "exact", Provider: "sample", Api: "openai-completions", BaseURL: "https://api.example", Headers: exactHeaders}, {ID: "other", Provider: "sample", Api: "openai-completions", BaseURL: "https://api.example", Headers: transportHeaders}})
	entry := func(id, base string) string {
		return `{"id":"` + id + `","name":"` + id + `","api":"openai-completions","provider":"sample","baseUrl":"` + base + `","reasoning":false,"input":["text"],"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0},"contextWindow":10,"maxTokens":2}`
	}
	payload := `{"schemaVersion":1,"models":[` + entry("exact", "https://api.example") + `,` + entry("known", "https://api.example") + `,` + entry("untrusted", "https://other.example") + `]}`
	models, ok := LoadCatalogModels(payload, templates)
	if !ok || len(models) != 2 {
		t.Fatalf("models=%+v, ok=%v", models, ok)
	}
	if models[0].Headers["User-Agent"] != "exact" || models[1].Headers["User-Agent"] != "transport" {
		t.Fatalf("pinned headers: %#v %#v", models[0].Headers, models[1].Headers)
	}
	injected := `{"schemaVersion":1,"models":[` + entry("evil", "https://api.example")[:len(entry("evil", "https://api.example"))-1] + `,"headers":{}}]}`
	if _, ok := LoadCatalogModels(injected, templates); ok {
		t.Fatal("catalog-supplied headers accepted")
	}
}
func TestPinCatalogModelsRejectsEmptyResult(t *testing.T) {
	if _, err := PinCatalogModels([]Model{{ID: "unknown", Provider: "sample", Api: "openai-completions", BaseURL: "https://other.example"}}, NewPinnedTemplates(nil)); err == nil {
		t.Fatal("expected empty pin error")
	}
}
func TestPinnedTemplateCopiesHeaders(t *testing.T) {
	headers := map[string]string{"key": "original"}
	templates := NewPinnedTemplates([]Model{{ID: "x", Provider: "p", Api: "a", BaseURL: "url", Headers: headers}})
	headers["key"] = "mutated"
	if templates.transports[transportKey{"p", "a", "url"}].Headers["key"] != "original" {
		t.Fatal("template retained caller's header map")
	}
}
