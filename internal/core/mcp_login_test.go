package core

import "testing"

func TestMCPManagerOAuthConfigAndLoginContext(t *testing.T) {
	oauth := true
	manager := NewMCPManager(MCPManagerOptions{
		AuthStorage: NewInMemoryAuthStorage(AuthStorageData{}, NewMcpOAuth(nil)),
		GetUserServers: func() map[string]McpServerConfig {
			return map[string]McpServerConfig{
				"slack":  {Type: "http", URL: "https://mcp.slack.com/mcp", OAuth: &oauth},
				"custom": {Type: "http", URL: "https://example.com/mcp", OAuth: &oauth},
			}
		},
	})
	config := manager.OAuthConfig("slack")
	if config == nil || config.ClientID == nil || *config.ClientID != "1601185624273.8899143856786" || config.CallbackPort == nil || *config.CallbackPort != 3118 {
		t.Fatalf("Slack defaults missing: %#v", config)
	}
	if manager.OAuthConfig("missing") != nil {
		t.Fatal("unknown integration unexpectedly has OAuth config")
	}
	if _, err := manager.LoginContext("missing"); err == nil || err.Error() != "Unknown MCP integration: missing" {
		t.Fatalf("unexpected unknown integration error: %v", err)
	}
	context, err := manager.LoginContext("custom")
	if err != nil || context.config.URL != "https://example.com/mcp" {
		t.Fatalf("unexpected login context: %#v, %v", context, err)
	}
}

func TestMcpOAuthIntegrationCredentialRules(t *testing.T) {
	provider := NewMcpOAuthWithHTTP(nil, nil)
	credential := AuthCredential{Type: "oauth", Access: "access"}
	if key := provider.APIKeyFor("mcp:server", credential); key == nil || *key != "access" {
		t.Fatalf("OAuth access token not exposed: %v", key)
	}
	if key := provider.APIKeyFor("mcp:server", AuthCredential{Type: "api_key", Key: "key"}); key != nil {
		t.Fatalf("non-OAuth credential exposed as API key: %v", key)
	}
	if _, err := provider.Refresh("other:server", AuthStorageData{}); err == nil || err.Error() != "the MCP token refresh failed" {
		t.Fatalf("unexpected refresh failure: %v", err)
	}
}
