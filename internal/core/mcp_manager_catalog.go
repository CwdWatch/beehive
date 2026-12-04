package core

import (
	"fmt"
	"strings"
	"time"
)

// StaticTokenInstall reports verification and persistence of a pasted MCP token.
type StaticTokenInstall struct {
	Endpoint  string  `json:"endpoint"`
	Verified  bool    `json:"verified"`
	ToolCount *int    `json:"toolCount,omitempty"`
	Error     *string `json:"error,omitempty"`
}

// InstallStaticMcpToken stores a token bound to its approved endpoint, probes it,
// then commits the result only if the credential has not changed meanwhile.
func InstallStaticMcpToken(auth *AuthStorage, store *McpConnectionStore, server, label, endpoint, token string) (StaticTokenInstall, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return StaticTokenInstall{}, fmt.Errorf("The pasted token is empty.")
	}
	provider := "mcp:" + server
	auth.Set(provider, AuthCredential{Type: "mcp-static-token", Bearer: token, Endpoint: &endpoint})
	count, probeErr := ProbeMcpEndpoint(endpoint, token)
	record := NewPendingMcpConnectionRecord(server, server, label, endpoint)
	if probeErr == nil {
		record.Status = McpConnectionConnected
		now := uint64(time.Now().UnixMilli())
		record.VerifiedAt = &now
		record.ToolCount = &count
	} else if probeErr == ErrProbeUnauthorized {
		record.Status = McpConnectionError
		message := PROBE_ERROR_UNAUTHORIZED
		record.LastError = &message
	} else {
		message := probeErr.Error()
		record.LastError = &message
	}
	current, ok := auth.GetAll().Credential(provider)
	stillCurrent := ok && current.Type == "mcp-static-token" && current.Bearer == token && current.Endpoint != nil && *current.Endpoint == endpoint
	committed, err := store.ApplyVerifyResult(record, stillCurrent)
	if err != nil {
		return StaticTokenInstall{}, fmt.Errorf("connection record write failed: %w", err)
	}
	if !committed {
		message := "credential-changed"
		return StaticTokenInstall{Endpoint: endpoint, Error: &message}, nil
	}
	stored, ok := store.Get(server)
	if !ok {
		return StaticTokenInstall{Endpoint: endpoint}, nil
	}
	return StaticTokenInstall{Endpoint: endpoint, Verified: stored.Status == McpConnectionConnected, ToolCount: stored.ToolCount, Error: stored.LastError}, nil
}

// RemoveMcpConnection removes the stored credential and durable endpoint pin.
func RemoveMcpConnection(auth *AuthStorage, store *McpConnectionStore, server string) (bool, error) {
	provider := "mcp:" + server
	auth.Remove(provider)
	removed := len(auth.DrainErrors()) == 0
	if err := store.Remove(server); err != nil {
		return false, fmt.Errorf("connection record write failed: %w", err)
	}
	return removed, nil
}
