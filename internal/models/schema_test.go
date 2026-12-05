package models

import "testing"

func TestParseModelCatalogPoliciesAndStrictSchema(t *testing.T) {
	valid := `{"schemaVersion":1,"generatedAt":"now","models":[{"id":"model-a","name":"Model A","api":"openai-completions","provider":"openai","baseUrl":"https://example.test","reasoning":false,"input":["text"],"cost":{"input":1,"output":2,"cacheRead":0.1,"cacheWrite":1.25},"contextWindow":128000,"maxTokens":4096}]}`
	parsed, err := ParseModelCatalog([]byte(valid), Reject)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.SchemaVersion != 1 || len(parsed.Models) != 1 || parsed.Models[0].ID != "model-a" || parsed.Models[0].Cost.CacheWrite != 1.25 {
		t.Fatalf("parsed=%+v", parsed)
	}
	bad := `{"schemaVersion":1,"models":[{"id":"model-a","name":"Model A","api":"openai-completions","provider":"openai","baseUrl":"","reasoning":false,"input":["text"],"cost":{"input":1,"output":2,"cacheRead":0,"cacheWrite":0},"contextWindow":100,"maxTokens":10,"headers":{}}]}`
	if _, err := ParseModelCatalog([]byte(bad), Reject); err == nil {
		t.Fatal("unknown headers key was accepted")
	}
	partial := `{"schemaVersion":1,"models":[{"id":"bad","name":"bad","api":"openai-completions","provider":"openai","baseUrl":"","reasoning":false,"input":[],"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0},"contextWindow":1,"maxTokens":1},{"id":"good","name":"good","api":"openai-completions","provider":"openai","baseUrl":"","reasoning":false,"input":["text"],"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0},"contextWindow":1,"maxTokens":1}]}`
	parsed, err = ParseModelCatalog([]byte(partial), SkipInvalid)
	if err != nil || len(parsed.Models) != 1 || parsed.Models[0].ID != "good" {
		t.Fatalf("skip invalid: %+v, %v", parsed, err)
	}
}
func TestParseModelCatalogRejectsDuplicatesEvenWhenSkipping(t *testing.T) {
	entry := `{"id":"same","name":"same","api":"openai-completions","provider":"openai","baseUrl":"","reasoning":false,"input":["text"],"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0},"contextWindow":1,"maxTokens":1}`
	payload := `{"schemaVersion":1,"models":[` + entry + `,` + entry + `]}`
	if _, err := ParseModelCatalog([]byte(payload), SkipInvalid); err == nil {
		t.Fatal("duplicate accepted")
	}
}
