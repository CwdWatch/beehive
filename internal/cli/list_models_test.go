package cli

import (
	"github.com/csmoke66/beehive/internal/types"
	"testing"
)

func TestTokenCountMatchesModelCatalogFormatting(t *testing.T) {
	for _, tc := range []struct {
		n    int64
		want string
	}{{0, "0"}, {100, "100"}, {128000, "128K"}, {163840, "163.8K"}, {1000000, "1M"}, {1310720, "1.3M"}} {
		if got := tokenCount(tc.n); got != tc.want {
			t.Errorf("tokenCount(%d)=%q, want %q", tc.n, got, tc.want)
		}
	}
}

func TestFuzzyModelsMatchesSwappedDigitLetterGroups(t *testing.T) {
	models := []types.Model{{Provider: "test", ID: "1m-model"}, {Provider: "test", ID: "other"}}
	got := fuzzyModels(models, "m1")
	if len(got) != 1 || got[0].ID != "1m-model" {
		t.Fatalf("fuzzy result = %#v", got)
	}
}

func TestFuzzyModelsUsesProviderAndIDWithBestMatchFirst(t *testing.T) {
	models := []types.Model{{Provider: "openai", ID: "gpt-4o"}, {Provider: "anthropic", ID: "claude-sonnet"}, {Provider: "openai", ID: "gpt-4.1"}}
	got := fuzzyModels(models, "gpt 41")
	if len(got) != 1 || got[0].ID != "gpt-4.1" {
		t.Fatalf("fuzzy result = %#v", got)
	}
	got = fuzzyModels(models, "openai")
	if len(got) != 2 || got[0].Provider != "openai" {
		t.Fatalf("provider fuzzy result = %#v", got)
	}
}
