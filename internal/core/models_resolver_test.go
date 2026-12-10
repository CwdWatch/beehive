package core

import (
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func resolverTestModel(provider, id, name string) types.Model {
	return types.Model{Provider: provider, ID: id, Name: name}
}

func TestResolveModelScopePatternsAndThinking(t *testing.T) {
	models := []types.Model{
		resolverTestModel("anthropic", "claude-sonnet-4-5", "Sonnet"),
		resolverTestModel("anthropic", "claude-sonnet-4-5-20250929", "Dated Sonnet"),
		resolverTestModel("openrouter", "openai/gpt-4o", "GPT-4o"),
	}
	got := ResolveModelScopeFromModels([]string{"anthropic/claude-sonnet-4-5*:high", "openrouter/openai/gpt-4[oa]"}, models)
	if len(got) != 3 {
		t.Fatalf("got %d scoped models: %+v", len(got), got)
	}
	if got[0].ThinkingLevel == nil || *got[0].ThinkingLevel != types.ThinkingLevelHigh {
		t.Fatalf("thinking level was not applied: %+v", got[0])
	}
	if got[1].ThinkingLevel == nil || *got[1].ThinkingLevel != types.ThinkingLevelHigh {
		t.Fatalf("glob thinking level was not applied: %+v", got[1])
	}
}

func TestResolveCLIModelProviderAndCustomID(t *testing.T) {
	models := []types.Model{
		resolverTestModel("anthropic", "claude-sonnet-4-5", "Sonnet"),
		resolverTestModel("anthropic", "claude-opus-4-7", "Opus"),
	}
	provider := "ANTHROPIC"
	got := ResolveCLIModel(&provider, "sonnet", models)
	if got.Model == nil || got.Model.ID != "claude-sonnet-4-5" || got.Error != nil {
		t.Fatalf("fuzzy provider model did not resolve: %+v", got)
	}
	got = ResolveCLIModel(&provider, "custom-id", models)
	if got.Model == nil || got.Model.ID != "custom-id" || got.Warning == nil {
		t.Fatalf("custom provider model did not resolve: %+v", got)
	}
}

func TestFailoverCandidatesRotateByCatalogOrder(t *testing.T) {
	available := []types.Model{
		resolverTestModel("a", "model", "A"),
		resolverTestModel("b", "model", "B"),
		resolverTestModel("c", "model", "C"),
		resolverTestModel("d", "model", "D"),
	}
	got := FailoverCandidates(&available[2], available)
	if len(got) != 3 || got[0].Provider != "d" || got[1].Provider != "a" || got[2].Provider != "b" {
		t.Fatalf("unexpected rotated candidates: %+v", got)
	}
}

func TestFailoverCandidatesFilterAndRankAvailableProviders(t *testing.T) {
	models := []types.Model{
		resolverTestModel("before", "other", "Before other"),
		resolverTestModel("current", "other", "Current other"),
		resolverTestModel("after", "other", "After other"),
		resolverTestModel("unavailable", "shared", "Unavailable"),
		resolverTestModel("before", "shared", "Before"),
		resolverTestModel("after", "shared", "After first"),
		resolverTestModel("after", "shared", "After duplicate"),
		resolverTestModel("current", "shared", "Current"),
	}
	registry := NewModelRegistry(models, []string{"before", "current", "after"})
	current := resolverTestModel("current", "shared", "Current")
	got := FailoverCandidates(&current, registry.GetAvailable())
	want := []types.Model{models[5], models[4]}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("candidates = %+v, want %+v", got, want)
	}
}
