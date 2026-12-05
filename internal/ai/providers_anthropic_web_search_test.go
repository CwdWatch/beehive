package ai

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestClaudeWebSearchRequestAndRendering(t *testing.T) {
	const token = "sk-ant-oat01-test-token"
	request, err := anthropicSearchRequest(token, "example query", 3)
	if err != nil {
		t.Fatal(err)
	}
	if request.Method != http.MethodPost || request.URL.String() != anthropicSearchURL {
		t.Fatalf("request = %s %s", request.Method, request.URL)
	}
	if request.Header.Get("Authorization") != "Bearer "+token || request.Header.Get("anthropic-beta") != "oauth-2025-04-20" || request.Header.Get("anthropic-version") != anthropicVersion {
		t.Fatalf("unexpected request headers: %v", request.Header)
	}
	var payload map[string]any
	if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if payload["model"] != anthropicSearchModel {
		t.Fatalf("model = %v", payload["model"])
	}
	message := map[string]any{"type": "message", "role": "assistant", "stop_reason": "end_turn", "content": []any{
		map[string]any{"type": "web_search_tool_result", "content": []any{
			map[string]any{"type": "web_search_result", "title": "First", "url": "https://example.org/first"},
			map[string]any{"type": "web_search_result", "title": "Second\nsource", "url": "https://example.org/second"},
			map[string]any{"type": "web_search_result", "url": "javascript:unsafe"},
		}},
		map[string]any{"type": "text", "text": "ignore freeform text", "citations": []any{map[string]any{"type": "web_search_result_location", "url": "https://example.org/second"}}},
	}}
	got, err := renderClaudeWebSearch(message, token, 2)
	if err != nil {
		t.Fatal(err)
	}
	want := "Sources:\n- Second source: https://example.org/second\n- First: https://example.org/first"
	if got != want {
		t.Fatalf("render = %q, want %q", got, want)
	}
}

func TestClaudeWebSearchRejectsUnsafeAndIncompleteResponses(t *testing.T) {
	if err := checkAnthropicSearchStatus(http.StatusUnauthorized); err == nil || err.Error() != "Claude web search requires a Claude login" {
		t.Fatalf("401 error = %v", err)
	}
	if validAnthropicSearchURL("https://user:secret@example.org", "token") {
		t.Fatal("accepted URL credentials")
	}
	if validAnthropicSearchURL("https://example.org/token", "token") {
		t.Fatal("accepted URL containing token")
	}
	if _, err := renderClaudeWebSearch(map[string]any{"type": "message", "role": "assistant", "stop_reason": "max_tokens", "content": []any{}}, "token", 1); err == nil {
		t.Fatal("accepted incomplete result")
	}
}
