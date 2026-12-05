package models

import (
	"encoding/json"
	"reflect"
	"testing"

	catalogassets "github.com/csmoke66/beehive"
)

func TestModelCatalogFallbackAndEmbeddedCatalog(t *testing.T) {
	compiled := CompiledModels()
	fallback := NewModelCatalogFromDocument(`{broken`)
	if got := fallback.Models(); !reflect.DeepEqual(got, compiled) {
		t.Fatal("invalid catalog did not fall back to compiled models")
	}
	models := DefaultModelCatalog().Models()
	listedAnthropic := false
	for _, model := range models {
		if model.Provider == "anthropic" {
			listedAnthropic = true
			break
		}
	}
	if !listedAnthropic {
		t.Fatal("embedded catalog omitted anthropic models")
	}
	var raw struct {
		Models []struct {
			Provider string `json:"provider"`
		} `json:"models"`
	}
	if err := json.Unmarshal([]byte(catalogassets.ModelCatalogJSON), &raw); err != nil {
		t.Fatal(err)
	}
	listed := make(map[string]struct{})
	for _, model := range raw.Models {
		listed[model.Provider] = struct{}{}
	}
	loaded := make(map[string]struct{})
	for _, model := range models {
		loaded[model.Provider] = struct{}{}
	}
	if !reflect.DeepEqual(loaded, listed) {
		t.Fatalf("loaded provider set %v differs from catalog %v", loaded, listed)
	}
}
