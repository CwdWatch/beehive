package ai

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestFallbackCatalogScaleAndLookup(t *testing.T) {
	providers := GetProviders()
	want := []string{"anthropic", "deepseek", "openai", "openai-codex", "openrouter", "orcarouter"}
	if !reflect.DeepEqual(providers, want) {
		t.Fatalf("providers=%v want %v", providers, want)
	}
	total := 0
	for _, p := range providers {
		total += len(GetModels(p))
	}
	if total != 9 {
		t.Fatalf("models=%d want 9", total)
	}
	m := GetModel("anthropic", "claude-fable-5")
	if m == nil || !m.Reasoning || m.ContextWindow == 0 {
		t.Fatalf("known fallback model missing or incomplete: %+v", m)
	}
	if GetModel("missing", "model") != nil || len(GetModels("missing")) != 0 {
		t.Fatal("unknown model lookup should be empty")
	}
}

func TestShippedCatalogUsesSupportedProviders(t *testing.T) {
	data, err := os.ReadFile("../../catalog/models.json")
	if err != nil {
		t.Fatal(err)
	}
	var catalog struct {
		Models []struct {
			Provider string `json:"provider"`
		} `json:"models"`
	}
	if err := json.Unmarshal(data, &catalog); err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{}
	for _, provider := range GetProviders() {
		allowed[provider] = true
	}
	for _, model := range catalog.Models {
		if !allowed[model.Provider] {
			t.Errorf("unsupported provider in shipped catalog: %s", model.Provider)
		}
	}
}
