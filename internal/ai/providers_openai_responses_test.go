package ai

import (
	"strings"
	"testing"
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
}

func TestOpenAIResponsesHeaderOverridesAndCompatibility(t *testing.T) {
	send := false
	long := false
	compat := GetOpenAIResponsesCompatibility(&send, &long)
	session := "s"
	headers := BuildOpenAIResponsesHeaders("openai", "key", map[string]string{"authorization": "model"}, map[string]string{"AUTHORIZATION": "option"}, &session, compat.SendSessionIDHeader)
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
