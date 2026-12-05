package ai

import "testing"

func TestOpenAIResponsesCacheAndParams(t *testing.T) {
	compat := GetOpenAIResponsesCompatibility(nil, nil)
	sid := "sess"
	params := BuildOpenAIResponsesParams("gpt-5.6", "openai", []any{}, map[string]any{"session_id": sid, "temperature": 0.2, "reasoning": map[string]any{"effort": "high"}}, CacheRetentionLong, compat)
	if params["prompt_cache_key"] != sid || params["prompt_cache_retention"] != "24h" || params["stream"] != true {
		t.Fatalf("unexpected params: %#v", params)
	}
	if params["include"] == nil {
		t.Fatalf("reasoning include missing: %#v", params)
	}
	if ResponsesAPIBaseURL("https://example.test/v1///") != "https://example.test/v1/responses" {
		t.Fatal("base URL was not normalized")
	}
}
