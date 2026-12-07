package ai

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestOpenAIResponsesCacheAndParams(t *testing.T) {
	compat := GetOpenAIResponsesCompatibility(nil, nil)
	sid := "sess"
	params := BuildOpenAIResponsesParams("gpt-5.6", "openai", []any{}, map[string]any{"session_id": sid, "temperature": 0.2, "reasoning": map[string]any{"effort": "high"}}, CacheRetentionLong, compat)
	if params["prompt_cache_key"] != sid || params["prompt_cache_options"].(map[string]any)["ttl"] != "12h" || params["stream"] != true {
		t.Fatalf("unexpected params: %#v", params)
	}
	if params["include"] == nil {
		t.Fatalf("reasoning include missing: %#v", params)
	}
	if ResponsesAPIBaseURL("https://example.test/v1///") != "https://example.test/v1/responses" {
		t.Fatal("base URL was not normalized")
	}
	legacy := BuildOpenAIResponsesParams("gpt-5.5", "openai", []any{}, nil, CacheRetentionLong, compat)
	if legacy["prompt_cache_retention"] != "24h" || legacy["prompt_cache_options"] != nil {
		t.Fatalf("legacy OpenAI model should use prompt_cache_retention: %#v", legacy)
	}
	proxy := BuildOpenAIResponsesParams("gpt-5.6-luna", "opencode-go", []any{}, nil, CacheRetentionLong, compat)
	if proxy["prompt_cache_retention"] != "24h" {
		t.Fatalf("non-OpenAI providers retain the legacy cache value: %#v", proxy)
	}
}

func TestOpenAIResponsesHeaderOverridesAndCompatibility(t *testing.T) {
	send := false
	long := false
	compat := GetOpenAIResponsesCompatibility(&send, &long)
	session := "s"
	headers := BuildOpenAIResponsesHeaders("openai", "key", map[string]string{"authorization": "model"}, map[string]string{"AUTHORIZATION": "option"}, &session, &session, compat.SendSessionIDHeader)
	authorizationCount := 0
	for _, h := range headers {
		if strings.EqualFold(h[0], "authorization") {
			authorizationCount++
			if h[1] != "option" {
				t.Fatalf("authorization override lost: %#v", headers)
			}
		}
		if h[0] == "session_id" {
			t.Fatalf("disabled session header included: %#v", headers)
		}
	}
	if authorizationCount != 1 {
		t.Fatalf("expected one authorization header: %#v", headers)
	}
	if compat.SendSessionIDHeader || compat.SupportsLongCacheRetention {
		t.Fatalf("compat overrides ignored: %#v", compat)
	}
}

func TestOpenAIResponsesCacheNoneAndCopilotTier(t *testing.T) {
	compat := GetOpenAIResponsesCompatibility(nil, nil)
	sid := "s"
	params := BuildOpenAIResponsesParams("gpt-5.6", "openai", []any{}, map[string]any{"session_id": sid, "service_tier": "auto"}, CacheRetentionNone, compat)
	if _, ok := params["prompt_cache_key"]; ok {
		t.Fatalf("cache key with retention disabled: %#v", params)
	}
	if params["prompt_cache_options"].(map[string]any)["mode"] != "explicit" {
		t.Fatalf("explicit cache mode missing: %#v", params)
	}
	copilot := BuildOpenAIResponsesParams("gpt-5.6", "github-copilot", []any{}, map[string]any{"service_tier": "auto"}, CacheRetentionShort, compat)
	if _, ok := copilot["service_tier"]; ok {
		t.Fatalf("Copilot rejects service_tier field: %#v", copilot)
	}
}

func TestOpenAIResponsesCompatibilityReadsRawModelFields(t *testing.T) {
	var model Model
	if err := json.Unmarshal([]byte(`{"id":"m","name":"m","api":"openai-responses","provider":"xai","baseUrl":"https://api.x.ai/v1","reasoning":true,"input":["text"],"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0},"contextWindow":1000,"maxTokens":100,"compat":{"supportsLongCacheRetention":false}}`), &model); err != nil {
		t.Fatal(err)
	}
	compat := GetOpenAIResponsesCompatibilityForModel(model)
	if !compat.SendSessionIDHeader || compat.SupportsLongCacheRetention {
		t.Fatalf("shared-key compat was not read with Responses defaults: %#v", compat)
	}
	defaults := GetOpenAIResponsesCompatibilityForModel(Model{})
	if !defaults.SendSessionIDHeader || !defaults.SupportsLongCacheRetention {
		t.Fatalf("absent compat must enable both defaults: %#v", defaults)
	}
}

func TestOpenAIResponsesCacheDisabledKeepsOnlyProviderSessionHeader(t *testing.T) {
	sessionID := "session"
	headers := BuildOpenAIResponsesHeaders("opencode", "key", nil, nil, nil, &sessionID, true)
	var requestID, sessionHeader, opencodeSession bool
	for _, header := range headers {
		switch header[0] {
		case "session_id":
			sessionHeader = true
		case "x-client-request-id":
			requestID = true
		case "x-opencode-session":
			opencodeSession = header[1] == sessionID
		}
	}
	if sessionHeader || requestID || !opencodeSession {
		t.Fatalf("cache-disabled session headers do not match provider behavior: %#v", headers)
	}
}

func TestOpenAIResponsesMapAddressableModelGetsDefaultReasoningEffort(t *testing.T) {
	low := "low"
	model := Model{
		ID: "gpt-5.3-chat-latest", Provider: "openai", Reasoning: false,
		ThinkingLevelMap: map[ModelThinkingLevel]*string{ModelThinkingLevel("low"): &low},
	}
	params := BuildOpenAIResponsesParamsForModel(model, Context{}, nil, CacheRetentionShort, GetOpenAIResponsesCompatibility(nil, nil))
	reasoning, ok := params["reasoning"].(map[string]any)
	if !ok || reasoning["effort"] != "none" {
		t.Fatalf("map-addressable model should receive the default off effort: %#v", params)
	}
	xhigh := "xhigh"
	model.ThinkingLevelMap[ModelThinkingLevel("xhigh")] = &xhigh
	params = BuildOpenAIResponsesParamsForModel(model, Context{}, map[string]any{"reasoning_effort": "xhigh"}, CacheRetentionShort, GetOpenAIResponsesCompatibility(nil, nil))
	reasoning, ok = params["reasoning"].(map[string]any)
	if !ok || reasoning["effort"] != "xhigh" || reasoning["summary"] != "auto" || params["include"] == nil {
		t.Fatalf("map-addressable model should preserve the requested effort: %#v", params)
	}
}

func TestConvertResponsesMessagesCompactsOpaqueUserContent(t *testing.T) {
	model := Model{ID: "m", Provider: "openai", Api: "openai-responses"}
	context := Context{Messages: []types.Message{{
		Role: "user",
		User: &types.UserMessage{Content: types.UserContent{Blocks: []types.UserContentBlock{{Raw: json.RawMessage("{ \"z\": 1e+00, \"type\": \"custom\", \"label\": \"\u2028\", \"a\": 2 }")}}}},
	}}}
	got := ConvertResponsesMessagesForModel(model, context, []string{"openai"}, true)
	if len(got) != 1 {
		t.Fatalf("unexpected input messages: %#v", got)
	}
	message := got[0].(map[string]any)
	content := message["content"].([]any)
	block := content[0].(map[string]any)
	if block["type"] != "input_text" || block["text"] != "{\"z\":1.0,\"type\":\"custom\",\"label\":\"\u2028\",\"a\":2}" {
		t.Fatalf("opaque block was not compacted: %#v", block)
	}
}
