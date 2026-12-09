package core

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestStripJSONCommentsPreservesStrings(t *testing.T) {
	input := `{"providers":{"local":{"baseUrl":"http://localhost", // comment
		"label":"comma,] // text",},},}`
	var got map[string]any
	if err := json.Unmarshal([]byte(StripJSONComments(input)), &got); err != nil {
		t.Fatal(err)
	}
	provider := got["providers"].(map[string]any)["local"].(map[string]any)
	if provider["baseUrl"] != "http://localhost" || provider["label"] != "comma,] // text" {
		t.Fatalf("comment stripping changed string data: %#v", provider)
	}
}

func TestLoadCustomModelsUsesProviderDefaultsAndExplicitLimits(t *testing.T) {
	content := `{"providers":{"openai":{"models":[
		{"id":"configured","input":["text","image","video"],"maxTokens":65536,"thinkingLevelMap":{"off":null,"xhigh":"xhigh"}},
		{"id":"defaulted"}
	]}}}`
	result := LoadCustomModels(content, func(string) bool { return true }, func(string) (string, string, bool) {
		return "openai-completions", "http://localhost/v1", true
	})
	if result.Error != nil {
		t.Fatal(*result.Error)
	}
	if len(result.Models) != 2 {
		t.Fatalf("got %d custom models", len(result.Models))
	}
	configured, defaulted := result.Models[0], result.Models[1]
	if configured.Api != "openai-completions" || configured.BaseURL != "http://localhost/v1" || configured.MaxTokens != 65_536 || !configured.MaxTokensExplicit {
		t.Fatalf("configured model defaults or limits are wrong: %+v", configured)
	}
	if len(configured.Input) != 3 || configured.Input[2] != types.ModelInputVideo {
		t.Fatalf("video input was lost: %+v", configured.Input)
	}
	if configured.ThinkingLevelMap[types.ThinkingLevelOff] != nil || configured.ThinkingLevelMap[types.ThinkingLevelXhigh] == nil || *configured.ThinkingLevelMap[types.ThinkingLevelXhigh] != "xhigh" {
		t.Fatalf("thinking-level map was lost: %+v", configured.ThinkingLevelMap)
	}
	if defaulted.ContextWindow != 128_000 || defaulted.MaxTokens != 16_384 || defaulted.MaxTokensExplicit {
		t.Fatalf("default limits are wrong: %+v", defaulted)
	}
}

func TestLoadCustomModelsValidatesCustomProvidersAndCollectsOverrides(t *testing.T) {
	content := `{"providers":{"openai":{"baseUrl":"http://localhost/v1","apiKey":"local","api":"openai-completions","authHeader":false,"headers":{"X-Provider":"provider"},"compat":{"supportsStore":true},"modelOverrides":{"m":{"name":"Renamed"}},"models":[{"id":"m","headers":{"X-Model":"model"}}]}}}`
	result := LoadCustomModels(content, func(string) bool { return false }, nil)
	if result.Error != nil {
		t.Fatal(*result.Error)
	}
	if len(result.Models) != 1 || result.Models[0].Name != "m" || result.Models[0].Headers["X-Model"] != "model" {
		t.Fatalf("custom model not loaded: %+v", result.Models)
	}
	requestConfig := result.ProviderRequestConfigs["openai"]
	if requestConfig.APIKey == nil || *requestConfig.APIKey != "local" || requestConfig.AuthHeader == nil || *requestConfig.AuthHeader || requestConfig.Headers["X-Provider"] != "provider" {
		t.Fatalf("provider request auth config was not collected: %+v", requestConfig)
	}
	if result.ProviderOverrides["openai"].Compat == nil || result.ModelOverrides["openai"]["m"].Name == nil || *result.ModelOverrides["openai"]["m"].Name != "Renamed" {
		t.Fatalf("provider/model overrides were lost: %+v", result)
	}
	missingKey := LoadCustomModels(`{"providers":{"openai":{"baseUrl":"http://localhost/v1","models":[{"id":"m","api":"openai-completions"}]}}}`, func(string) bool { return false }, nil)
	if missingKey.Error == nil {
		t.Fatal("custom provider without apiKey was accepted")
	}
}

func TestApplyModelOverrideMergesFieldsAndNestedCompatRouting(t *testing.T) {
	base := types.Model{
		ID: "m", Name: "Model", Input: []types.ModelInput{types.ModelInputText},
		Cost: types.ModelCost{Input: 1, Output: 2}, ContextWindow: 1000, MaxTokens: 100,
		ThinkingLevelMap: map[types.ModelThinkingLevel]*string{types.ThinkingLevelHigh: nil},
		Headers:          map[string]string{"base": "kept"},
		Compat:           compatFromConfig(json.RawMessage(`{"supportsStore":false,"openRouterRouting":{"order":"base","allowFallbacks":false}}`)),
	}
	outputCost := 9.0
	maxTokens := uint64(200)
	over := &ModelOverride{
		Name: customModelStringPointer("Renamed"), MaxTokens: &maxTokens,
		Cost: &ModelCostConfig{Output: &outputCost}, Input: []string{"text", "video"},
		ThinkingLevelMap: map[string]*string{"xhigh": customModelStringPointer("xhigh")},
		Headers:          map[string]string{"base": "overridden", "extra": "added"},
		Compat:           json.RawMessage(`{"supportsStore":true,"openRouterRouting":{"order":"override","onlyFree":true}}`),
	}
	got := ApplyModelOverride(&base, over)
	if got.Name != "Renamed" || got.MaxTokens != maxTokens || !got.MaxTokensExplicit || got.Cost.Input != 1 || got.Cost.Output != 9 || got.Headers["base"] != "overridden" || got.Headers["extra"] != "added" {
		t.Fatalf("override fields were not merged: %+v", got)
	}
	if len(got.Input) != 2 || got.Input[1] != types.ModelInputVideo || got.ThinkingLevelMap[types.ThinkingLevelHigh] != nil || *got.ThinkingLevelMap[types.ThinkingLevelXhigh] != "xhigh" {
		t.Fatalf("input/thinking override was not merged: %+v", got)
	}
	encoded, err := json.Marshal(got.Compat.Raw)
	if err != nil {
		t.Fatal(err)
	}
	var compat map[string]any
	if err = json.Unmarshal(encoded, &compat); err != nil {
		t.Fatal(err)
	}
	routing := compat["openRouterRouting"].(map[string]any)
	if compat["supportsStore"] != true || routing["order"] != "override" || routing["allowFallbacks"] != false || routing["onlyFree"] != true {
		t.Fatalf("compat routing merge was wrong: %#v", compat)
	}
}

func TestModelOverrideDoesNotMarkUnconfiguredMaxTokens(t *testing.T) {
	base := types.Model{MaxTokens: 65_536}
	got := ApplyModelOverride(&base, &ModelOverride{Name: customModelStringPointer("new")})
	if got.MaxTokens != 65_536 || got.MaxTokensExplicit {
		t.Fatalf("unrelated override changed max-token explicitness: %+v", got)
	}
}

func TestRemovedProviderConfigIsRejected(t *testing.T) {
	result := LoadCustomModels(`{"providers":{"google":{"baseUrl":"https://example.com","apiKey":"key","api":"openai-completions","models":[{"id":"model"}]}}}`, nil, nil)
	if result.Error == nil || !strings.Contains(*result.Error, "google") || !strings.Contains(*result.Error, "no longer supported") {
		t.Fatalf("expected clear removed-provider error, got %+v", result)
	}
}

func customModelStringPointer(value string) *string { return &value }
