package core

import "context"

// RunMcpOAuthLogin runs the shared MCP OAuth protocol for the CLI's interactive surface.
func RunMcpOAuthLogin(ctx context.Context, http OAuthHttp, config McpOAuthConfig, ui McpLoginUi) (AuthCredential, error) {
	return mcpLogin(ctx, http, config, ui)
}

// McpCredentialFieldPromptLabel formats the one credential requested by a pasteable service.
func McpCredentialFieldPromptLabel(service McpServiceDescriptor, field McpSetupField) string {
	return mcpCredentialFieldPromptLabel(service, field)
}
