package ai

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestNormalizeToolCallID(t *testing.T) {
	if got := NormalizeToolCallID("foreign|call:1", "other"); got != "foreign" {
		t.Fatalf("got %q", got)
	}
	if got := NormalizeToolCallID("abcdefghijklmnopqrstuvwxyz0123456789XYZ123456789", "openai"); len(got) != 40 {
		t.Fatalf("expected truncation, got %q", got)
	}
}
func TestMapCompletionsStopReason(t *testing.T) {
	reason, msg := MapCompletionsStopReason("content_filter")
	if reason != CompletionsError || msg != "Provider finish_reason: content_filter" {
		t.Fatalf("got %q %q", reason, msg)
	}
}

func TestConvertOpenAICompletionMessages(t *testing.T) {
	system := "sys"
	model := &Model{Provider: "openai", ID: "m", Reasoning: true}
	ctx := &Context{SystemPrompt: &system, Messages: []types.Message{{Role: "user", User: &UserMessage{Content: UserContent{Text: "hello"}}}}}
	got := ConvertOpenAICompletionMessages(model, ctx, OpenAICompatSettings{SupportsDeveloperRole: true})
	if len(got) != 2 || got[0]["role"] != "developer" || got[1]["content"] != "hello" {
		t.Fatalf("unexpected messages: %#v", got)
	}
}

func TestBuildOpenAICompletionParams(t *testing.T) {
	model := &Model{ID: "m", Provider: "openai", BaseURL: "https://api.openai.com/v1", Reasoning: false}
	ctx := &Context{}
	p := BuildOpenAICompletionParams(model, ctx, nil, OpenAICompatSettings{SupportsStore: true, SupportsUsageInStreaming: true, SupportsLongCacheRetention: true, MaxTokensField: "max_tokens"}, CacheRetentionLong, nil)
	if p["model"] != "m" || p["stream"] != true || p["store"] != false || p["prompt_cache_retention"] != "24h" {
		t.Fatalf("unexpected params: %#v", p)
	}
}

func TestParseOpenAICompletionUsageReportedCost(t *testing.T) {
	model := &Model{Cost: ModelCost{}}
	got := ParseOpenAICompletionUsage(map[string]any{"prompt_tokens": float64(10), "completion_tokens": float64(5), "prompt_tokens_details": map[string]any{"cached_tokens": float64(4), "cache_write_tokens": float64(2)}, "cost": float64(0.5)}, model, nil)
	if got.Input != 4 || got.CacheRead != 2 || got.CacheWrite != 2 || got.Output != 5 || float64(got.Cost.Total) != 0.5 {
		t.Fatalf("unexpected usage: %#v", got)
	}
}

func TestOpenAICompletionProviderAndCacheDefaults(t *testing.T) {
	var _ Provider = OpenAICompletionsProvider{}
	t.Setenv("BEEHIVE_CACHE_RETENTION", "long")
	if got := ResolveOpenAICompletionCacheRetention(nil); got != CacheRetentionLong {
		t.Fatalf("retention=%q", got)
	}
	cache := GetOpenAICompletionCacheControl(OpenAICompatSettings{CacheControlFormat: "anthropic", SupportsLongCacheRetention: true}, CacheRetentionLong)
	if cache == nil || cache.TTL != "1h" {
		t.Fatalf("cache=%#v", cache)
	}
}
func TestOpenAICompletionToolChoiceJSON(t *testing.T) {
	got, err := json.Marshal(ToolChoice{Kind: ToolChoiceFunction, Name: "lookup"})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"function":{"name":"lookup"},"type":"function"}` {
		t.Fatalf("choice=%s", got)
	}
}
