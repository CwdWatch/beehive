package core

import (
	"context"
	"errors"
)

// CliBridgeMcpOAuthLogin performs the shared MCP OAuth login and persists its credential.
func CliBridgeMcpOAuthLogin(ctx context.Context, agentDir string, config McpOAuthConfig, ui McpLoginUi) error {
	credential, err := mcpLogin(ctx, NewReqwestOAuthHttp(), config, ui)
	if err != nil {
		return err
	}
	storage := NewFileAuthStorage(agentDir, NoOAuth{})
	storage.Set("mcp:"+config.Server, credential)
	if failures := storage.DrainErrors(); len(failures) > 0 {
		return errors.New(failures[0])
	}
	return nil
}

// CliBridgeMcpOAuthLogout removes the persisted MCP OAuth credential.
func CliBridgeMcpOAuthLogout(agentDir, server string) error {
	storage := NewFileAuthStorage(agentDir, NoOAuth{})
	storage.Logout("mcp:" + server)
	if failures := storage.DrainErrors(); len(failures) > 0 {
		return errors.New(failures[0])
	}
	return nil
}
