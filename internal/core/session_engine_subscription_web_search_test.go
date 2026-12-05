package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestParseSubscriptionSearchRequest(t *testing.T) {
	request := func(query any, results any) []byte {
		t.Helper()
		encoded, err := json.Marshal(map[string]any{"query": query, "numResults": results})
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	parsed, err := ParseSubscriptionSearchRequest(request(" docs ", 2), "ChatGPT")
	if err != nil || parsed.Query != "docs" || parsed.NumResults != 2 {
		t.Fatalf("parsed request = (%+v, %v), want ({Query:docs NumResults:2}, nil)", parsed, err)
	}
	for _, count := range []any{0, -1, 1.5, "2", nil} {
		if _, err := ParseSubscriptionSearchRequest(request("docs", count), "Claude"); err == nil {
			t.Errorf("accepted invalid numResults %v", count)
		}
	}
	for _, query := range []any{"  ", 7, nil} {
		if _, err := ParseSubscriptionSearchRequest(request(query, 1), "Claude"); err == nil {
			t.Errorf("accepted invalid query %v", query)
		}
	}
}

func TestSubscriptionSearchRequiresOAuthLogin(t *testing.T) {
	agentDir := t.TempDir()
	data := `{"openai-codex":{"type":"api_key","key":"not-an-oauth-token"},"anthropic":{"type":"api_key","key":"not-an-oauth-token"}}`
	if err := os.WriteFile(filepath.Join(agentDir, "auth.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	var handlers HostRequestHandlers
	registerSubscriptionWebSearch(&handlers, agentDir)
	for _, entry := range []struct{ request, name string }{{"chatgpt_web_search", "ChatGPT"}, {"claude_web_search", "Claude"}} {
		handler, ok := handlers.Get(entry.request)
		if !ok {
			t.Fatalf("handler %q was not registered", entry.request)
		}
		payload, err := json.Marshal(map[string]any{"query": "docs", "numResults": 1})
		if err != nil {
			t.Fatal(err)
		}
		_, err = handler(HostRequestPayload{Data: payload})
		if err == nil || err.Error() != entry.name+" web search requires a "+entry.name+" login" {
			t.Errorf("%s handler error = %v", entry.name, err)
		}
	}
}

func TestLoadSubscriptionSearchTokenUsesSelectedProvider(t *testing.T) {
	agentDir := t.TempDir()
	authPath := filepath.Join(agentDir, "auth.json")
	if err := os.WriteFile(authPath, []byte(`{"anthropic":{"type":"oauth","access":"claude-access","expires":9999999999999}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	token, err := loadSubscriptionSearchToken(agentDir, subscriptionSearchClaude)
	if err != nil || token != "claude-access" {
		t.Fatalf("Claude token = (%q, %v), want (claude-access, nil)", token, err)
	}
	if _, err := loadSubscriptionSearchToken(agentDir, subscriptionSearchChatGPT); err == nil || err.Error() != "ChatGPT web search requires a ChatGPT login" {
		t.Fatalf("ChatGPT token error = %v", err)
	}
	if err := os.WriteFile(authPath, []byte(`{"anthropic":{"type":"oauth","access":"expired","expires":1}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSubscriptionSearchToken(agentDir, subscriptionSearchClaude); err == nil || err.Error() != "Unable to refresh the Claude login" {
		t.Fatalf("expired Claude token error = %v", err)
	}
}
