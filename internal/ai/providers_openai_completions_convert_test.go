package ai

import (
	"github.com/csmoke66/beehive/internal/types"
	"testing"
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
