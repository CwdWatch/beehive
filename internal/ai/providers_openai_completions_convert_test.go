package ai

import (
	"encoding/json"
	"reflect"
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

func TestBuildOpenAICompletionParamsReasoningFormat(t *testing.T) {
	model := &Model{ID: "m", Reasoning: true}
	disabled := false
	for _, format := range []string{"deepseek"} {
		t.Run(format, func(t *testing.T) {
			params := BuildOpenAICompletionParams(model, &Context{}, &OpenAICompletionOptions{ReasoningEnabled: &disabled}, OpenAICompatSettings{ThinkingFormat: format, SupportsReasoningEffort: true}, CacheRetentionNone, nil)
			if _, ok := params["reasoning_effort"]; ok {
				t.Fatalf("unexpected reasoning_effort for disabled %s: %#v", format, params)
			}
		})
	}
}

func TestBuildOpenAICompletionParamsAddsCacheControlToConvertedBlocks(t *testing.T) {
	model := &Model{ID: "m", Provider: "openai"}
	ctx := &Context{Messages: []types.Message{{
		Role: "user",
		User: &types.UserMessage{Content: types.UserContent{Blocks: []types.UserContentBlock{{Type: "text", Text: "hello"}}}},
	}}}
	compat := OpenAICompatSettings{CacheControlFormat: "anthropic", SupportsLongCacheRetention: true}
	cacheControl := GetOpenAICompletionCacheControl(compat, CacheRetentionLong)
	params := BuildOpenAICompletionParams(model, ctx, nil, compat, CacheRetentionLong, cacheControl)
	messages, ok := params["messages"].([]map[string]any)
	if !ok || len(messages) != 1 {
		t.Fatalf("unexpected messages: %#v", params["messages"])
	}
	blocks, ok := messages[0]["content"].([]map[string]any)
	if !ok || len(blocks) != 1 {
		t.Fatalf("unexpected user content: %#v", messages[0]["content"])
	}
	controlValue, ok := blocks[0]["cache_control"].(map[string]any)
	if !ok || controlValue["type"] != "ephemeral" || controlValue["ttl"] != "1h" {
		t.Fatalf("cache control missing from converted text block: %#v", messages[0])
	}
}

func TestParseOpenAICompletionUsageReportedCost(t *testing.T) {
	model := &Model{Cost: ModelCost{}}
	got := ParseOpenAICompletionUsage(map[string]any{"prompt_tokens": float64(10), "completion_tokens": float64(5), "prompt_tokens_details": map[string]any{"cached_tokens": float64(4), "cache_write_tokens": float64(2)}, "cost": float64(0.5)}, model, nil)
	if got.Input != 6 || got.CacheRead != 2 || got.CacheWrite != 2 || got.Output != 5 || float64(got.Cost.Total) != 0.5 {
		t.Fatalf("unexpected usage: %#v", got)
	}
}

func TestParseOpenAICompletionUsageRejectsFractionalTokenCounts(t *testing.T) {
	got := ParseOpenAICompletionUsage(map[string]any{"prompt_tokens": 10.5, "completion_tokens": 2.5}, &Model{}, nil)
	if got != (Usage{}) {
		t.Fatalf("fractional token counts must be ignored: %#v", got)
	}
}

func TestDetectOpenAICompatGenericDefaults(t *testing.T) {
	got := DetectOpenAICompat("custom", "https://api.x.ai/v1", "model")
	if !got.SupportsStore || !got.SupportsDeveloperRole || !got.SupportsReasoningEffort || got.ThinkingFormat != "openai" {
		t.Fatalf("generic completion defaults = %#v", got)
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

func TestConvertOpenAICompletionMessagesPreservesOpaqueUserBlock(t *testing.T) {
	model := &Model{Provider: "openai", ID: "m"}
	ctx := &Context{Messages: []types.Message{{
		Role: "user",
		User: &types.UserMessage{Content: types.UserContent{Blocks: []types.UserContentBlock{{Raw: json.RawMessage(`{ "value": "x", "type": "custom" }`)}}}},
	}}}
	got := ConvertOpenAICompletionMessages(model, ctx, OpenAICompatSettings{})
	blocks, ok := got[0]["content"].([]map[string]any)
	if len(got) != 1 || !ok || len(blocks) != 1 || blocks[0]["text"] != `{"value":"x","type":"custom"}` {
		t.Fatalf("opaque content was not serialized as text: %#v", got)
	}
}

func TestConvertOpenAICompletionMessagesIgnoresUnknownToolResultBlocks(t *testing.T) {
	call := types.ToolCall{ID: "call_1", Name: "lookup", Arguments: types.NewOrderedObject()}
	model := &Model{Provider: "openai", Api: "openai-completions", ID: "m", Input: []types.ModelInput{types.ModelInputImage}}
	ctx := &Context{Messages: []types.Message{
		{Role: "assistant", Assistant: &types.AssistantMessage{Api: model.Api, Provider: model.Provider, Model: model.ID, Content: []types.AssistantContentBlock{{Type: "toolCall", ToolCall: &call}}}},
		{Role: "toolResult", ToolResult: &types.ToolResultMessage{ToolCallID: call.ID, Content: []types.UserContentBlock{
			{Raw: json.RawMessage(`{"type":"custom","text":"unknown text"}`)},
			{Raw: json.RawMessage(`{"type":"custom","data":"UNKNOWN","mimeType":"image/png"}`)},
			{Type: "text", Text: "typed text"},
			{Type: "image", Data: "AAAA", MimeType: "image/png"},
		}}},
	}}
	got := ConvertOpenAICompletionMessages(model, ctx, OpenAICompatSettings{})
	want := []map[string]any{
		{"role": "assistant", "content": nil, "tool_calls": []map[string]any{{"id": "call_1", "type": "function", "function": map[string]any{"name": "lookup", "arguments": "{}"}}}},
		{"role": "tool", "content": "typed text", "tool_call_id": "call_1"},
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "Attached image(s) from tool result:"}, {"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,AAAA"}}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected converted messages:\n got: %#v\nwant: %#v", got, want)
	}
}

func TestConvertOpenAICompletionMessagesGroupsToolResultMedia(t *testing.T) {
	first := types.ToolCall{ID: "call_1", Name: "one", Arguments: types.NewOrderedObject()}
	second := types.ToolCall{ID: "call_2", Name: "two", Arguments: types.NewOrderedObject()}
	model := &Model{Provider: "openai", Api: "openai-completions", ID: "m", Input: []types.ModelInput{types.ModelInputImage}}
	ctx := &Context{Messages: []types.Message{
		{Role: "assistant", Assistant: &types.AssistantMessage{Api: model.Api, Provider: model.Provider, Model: model.ID, Content: []types.AssistantContentBlock{{Type: "toolCall", ToolCall: &first}, {Type: "toolCall", ToolCall: &second}}}},
		{Role: "toolResult", ToolResult: &types.ToolResultMessage{ToolCallID: first.ID, Content: []types.UserContentBlock{{Type: "image", Data: "AAAA", MimeType: "image/png"}}}},
		{Role: "toolResult", ToolResult: &types.ToolResultMessage{ToolCallID: second.ID, Content: []types.UserContentBlock{{Type: "image", Data: "BBBB", MimeType: "image/png"}}}},
		{Role: "user", User: &types.UserMessage{Content: types.UserContent{Text: "after"}}},
	}}
	got := ConvertOpenAICompletionMessages(model, ctx, OpenAICompatSettings{RequiresAssistantAfterToolResult: true})
	if len(got) != 6 || got[0]["role"] != "assistant" || got[1]["role"] != "tool" || got[2]["role"] != "tool" {
		t.Fatalf("tool results were not kept in order: %#v", got)
	}
	if got[3]["role"] != "assistant" || got[3]["content"] != "I have processed the tool results." {
		t.Fatalf("assistant bridge missing before media: %#v", got)
	}
	media, ok := got[4]["content"].([]map[string]any)
	if !ok || got[4]["role"] != "user" || len(media) != 3 {
		t.Fatalf("tool media was not aggregated: %#v", got[4])
	}
	if got[5]["role"] != "user" || got[5]["content"] != "after" {
		t.Fatalf("unexpected extra bridge after media: %#v", got)
	}
}
