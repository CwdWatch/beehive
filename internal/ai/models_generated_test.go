package ai

import "testing"

func TestFallbackCatalogScaleAndLookup(t *testing.T) {
	providers := GetProviders()
	if len(providers) != 32 {
		t.Fatalf("providers=%d want 32", len(providers))
	}
	total := 0
	for _, p := range providers {
		total += len(GetModels(p))
	}
	if total != 46 {
		t.Fatalf("models=%d want 46", total)
	}
	m := GetModel("anthropic", "claude-fable-5")
	if m == nil || !m.Reasoning || m.ContextWindow == 0 {
		t.Fatalf("known fallback model missing or incomplete: %+v", m)
	}
	if GetModel("missing", "model") != nil || len(GetModels("missing")) != 0 {
		t.Fatal("unknown model lookup should be empty")
	}
}
