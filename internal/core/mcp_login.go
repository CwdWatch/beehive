package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// McpLoginContext holds a detached OAuth setup and the store to persist the result into.
type McpLoginContext struct {
	server      string
	config      McpOAuthConfig
	authStorage *AuthStorage
}

// Run executes login without holding the MCP manager while waiting for user input.
func (c McpLoginContext) Run(ctx context.Context, ui McpLoginUi, http OAuthHttp) (AuthCredential, error) {
	credential, err := mcpLogin(ctx, http, c.config, ui)
	if err != nil {
		return AuthCredential{}, err
	}
	if loadError := c.authStorage.LoadError(); loadError != nil {
		return AuthCredential{}, errors.New("auth storage failed to load; login was not saved")
	}
	c.authStorage.Set(McpProviderID(c.server), credential)
	if failures := c.authStorage.DrainErrors(); len(failures) > 0 {
		return AuthCredential{}, fmt.Errorf("could not save login credentials: %s", failures[0])
	}
	return credential, nil
}

// OAuthConfig returns the OAuth setup for a known OAuth-backed HTTP integration.
func (m *MCPManager) OAuthConfig(server string) *McpOAuthConfig {
	integration, ok := m.integrations[server]
	if !ok || !integration.UsesOAuth || integration.Config.Type != "http" {
		return nil
	}
	config := integration.Config
	oauth := &McpOAuthConfig{
		Server: integration.Server, Label: integration.Label, URL: config.URL,
		ClientID: config.ClientID, CallbackPort: config.CallbackPort,
		ClientSecret: config.ClientSecret, Scopes: config.Scopes,
	}
	if config.URL == "https://mcp.slack.com/mcp" {
		if oauth.ClientID == nil {
			value := "1601185624273.8899143856786"
			oauth.ClientID = &value
		}
		if oauth.CallbackPort == nil {
			value := uint16(3118)
			oauth.CallbackPort = &value
		}
	}
	return oauth
}

// LoginContext resolves one OAuth integration and detaches the auth-store handle.
func (m *MCPManager) LoginContext(server string) (McpLoginContext, error) {
	config := m.OAuthConfig(server)
	if config == nil {
		return McpLoginContext{}, fmt.Errorf("Unknown MCP integration: %s", server)
	}
	return McpLoginContext{server: server, config: *config, authStorage: m.authStorage}, nil
}

// WireMCPBeginLogin installs the complete MCP OAuth login flow for host requests.
func WireMCPBeginLogin(manager *MCPManager, ui McpLoginUi, http OAuthHttp) {
	if http == nil {
		http = NewReqwestOAuthHttp()
	}
	manager.beginLogin = func(server string) error {
		loginContext, err := manager.LoginContext(server)
		if err != nil {
			return err
		}
		_, err = loginContext.Run(context.Background(), ui, http)
		return err
	}
}

// McpOAuth refreshes endpoint-bound MCP OAuth grants using the server's current configured secret.
type McpOAuth struct {
	http        OAuthHttp
	userServers func() map[string]McpServerConfig
}

func NewMcpOAuth(userServers func() map[string]McpServerConfig) *McpOAuth {
	return NewMcpOAuthWithHTTP(NewReqwestOAuthHttp(), userServers)
}

func NewMcpOAuthWithHTTP(http OAuthHttp, userServers func() map[string]McpServerConfig) *McpOAuth {
	if http == nil {
		http = NewReqwestOAuthHttp()
	}
	return &McpOAuth{http: http, userServers: userServers}
}

func (o *McpOAuth) APIKeyFor(_ string, credential AuthCredential) *string {
	if credential.Type != "oauth" {
		return nil
	}
	return &credential.Access
}

func (o *McpOAuth) Refresh(provider string, credentials AuthStorageData) (AuthCredential, error) {
	server, ok := strings.CutPrefix(provider, "mcp:")
	if !ok {
		return AuthCredential{}, errors.New("the MCP token refresh failed")
	}
	credential, ok := credentials.Credential(provider)
	if !ok || credential.Type != "oauth" || credential.Endpoint == nil {
		return AuthCredential{}, errors.New("the MCP token refresh failed")
	}
	var clientSecret *string
	if o.userServers != nil {
		if config, exists := o.userServers()[server]; exists && config.Type == "http" && config.URL == *credential.Endpoint {
			clientSecret = config.ClientSecret
		}
	}
	config := McpOAuthConfig{Server: server, Label: server, URL: *credential.Endpoint, ClientSecret: clientSecret}
	refreshed, err := mcpRefreshToken(context.Background(), o.http, config, credential)
	if err != nil {
		return AuthCredential{}, errors.New("the MCP token refresh failed")
	}
	return refreshed, nil
}
