package models

import (
	"strings"
	"testing"
)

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

func TestCatalogRepeatedKeysUseLastValue(t *testing.T) {
	entry := `{"id":"a","name":"A","api":"openai-completions","provider":"p","baseUrl":"","reasoning":false,"input":["text"],"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0},"contextWindow":1,"maxTokens":1}`
	parse := func(entry string) (ModelCatalogV1, error) {
		return ParseModelCatalog([]byte(`{"schemaVersion":1,"models":[`+entry+`]}`), Reject)
	}
	incompleteCost := strings.Replace(entry, `"contextWindow":1`, `"cost":{},"contextWindow":1`, 1)
	if _, err := parse(incompleteCost); err == nil {
		t.Fatal("repeated cost merged with the earlier object")
	}
	lastThinkingMap := strings.Replace(entry, `"reasoning":false`, `"reasoning":false,"thinkingLevelMap":{"unknown":"x"},"thinkingLevelMap":{"high":null}`, 1)
	parsed, err := parse(lastThinkingMap)
	if err != nil || len(parsed.Models[0].ThinkingLevelMap) != 1 {
		t.Fatalf("last thinking map: %+v, %v", parsed, err)
	}
}

func TestCatalogCompatResolvesNestedRepeatedKeys(t *testing.T) {
	entry := `{"id":"a","name":"A","api":"openai-completions","provider":"p","baseUrl":"","reasoning":false,"input":["text"],"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0},"contextWindow":1,"maxTokens":1,"compat":{"openRouterRouting":{"sort":{"by":"first","by":"last"},"max_price":{"prompt":9007199254740993}}}}`
	parsed, err := ParseModelCatalog([]byte(`{"schemaVersion":1,"models":[`+entry+`]}`), Reject)
	if err != nil {
		t.Fatal(err)
	}
	got := string(parsed.Models[0].Compat.Raw.Values["openRouterRouting"])
	want := `{"sort":{"by":"last"},"max_price":{"prompt":9007199254740993}}`
	if got != want {
		t.Fatalf("normalized compat = %s, want %s", got, want)
	}
}

func TestCatalogOptionalFieldsAndInvalidEntryPolicies(t *testing.T) {
	good := `{"id":"good","name":"Good","api":"openai-completions","provider":"p","baseUrl":"","reasoning":false,"input":["text"],"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0},"contextWindow":1,"maxTokens":1,"featured":null,"compat":{"openRouterRouting":{"sort":{"partition":null}}}}`
	bad := strings.Replace(good, `"id":"good"`, `"id":"bad"`, 1)
	bad = strings.Replace(bad, `"featured":null`, `"Featured":true`, 1)
	payload := []byte(`{"schemaVersion":1,"models":[` + good + `,` + bad + `]}`)
	if _, err := ParseModelCatalog(payload, Reject); err == nil {
		t.Fatal("Reject accepted incorrectly cased optional field")
	}
	parsed, err := ParseModelCatalog(payload, SkipInvalid)
	if err != nil || len(parsed.Models) != 1 || parsed.Models[0].ID != "good" || parsed.Models[0].Featured != nil || parsed.Models[0].Compat == nil {
		t.Fatalf("SkipInvalid: %+v, %v", parsed, err)
	}
}

func TestCatalogFieldNamesAndOptionalThinkingMap(t *testing.T) {
	entry := `{"id":"a","name":"A","api":"openai-completions","provider":"p","baseUrl":"","reasoning":false,"input":["text"],"cost":{"input":0,"output":0,"cacheRead":1,"cacheWrite":0},"contextWindow":1,"maxTokens":1}`
	parse := func(entry string) (ModelCatalogV1, error) {
		return ParseModelCatalog([]byte(`{"schemaVersion":1,"models":[`+entry+` ]}`), Reject)
	}
	for _, bad := range []string{
		strings.Replace(entry, `"name":"A"`, `"name":"A","Name":"other"`, 1),
		strings.Replace(entry, `"cacheRead":1`, `"CacheRead":1`, 1),
	} {
		if _, err := parse(bad); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	for _, tc := range []struct {
		entry   string
		present bool
	}{
		{entry, false},
		{strings.Replace(entry, `"reasoning":false`, `"reasoning":false,"thinkingLevelMap":null`, 1), false},
		{strings.Replace(entry, `"reasoning":false`, `"reasoning":false,"thinkingLevelMap":{}`, 1), true},
	} {
		parsed, err := parse(tc.entry)
		if err != nil || (parsed.Models[0].ThinkingLevelMap != nil) != tc.present {
			t.Fatalf("parsed=%+v err=%v", parsed, err)
		}
	}
	withUnknownCost := strings.Replace(entry, `"cacheRead":1`, `"cacheRead":1,"CacheRead":"ignored"`, 1)
	parsed, err := parse(withUnknownCost)
	if err != nil || parsed.Models[0].Cost.CacheRead != 1 {
		t.Fatalf("parsed=%+v err=%v", parsed, err)
	}
}
