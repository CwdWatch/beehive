package daemon

import (
	"encoding/json"

	"github.com/csmoke66/beehive/internal/core"
)

// MCPConnectionSnapshot is the single-read data set returned by get_mcp_connections.
type MCPConnectionSnapshot struct {
	Connections any `json:"connections"`
	Services    any `json:"services"`
	Credentials any `json:"credentials"`
	Diagnostics any `json:"catalogDiagnostics"`
}

type mcpManagerProvider interface{ ACPMCPManager() *core.MCPManager }

func (w *Worker) mcpManager(command string) (*core.MCPManager, *DaemonResponse) {
	provider, ok := w.Engine.(mcpManagerProvider)
	if !ok {
		failure := responseFailure(nil, command, "MCP connections are not available in this session", nil)
		return nil, &failure
	}
	manager := provider.ACPMCPManager()
	if manager == nil {
		failure := responseFailure(nil, command, "MCP connections are not available in this session", nil)
		return nil, &failure
	}
	return manager, nil
}

// HandleGetMCPConnections reloads local credentials and returns the connection roster and catalog views.
func (w *Worker) HandleGetMCPConnections() DaemonResponse {
	const command = "get_mcp_connections"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	manager, failure := w.mcpManager(command)
	if failure != nil {
		return *failure
	}
	_ = manager.ReloadAuthStorage() // A read failure leaves the previous credentials available.
	manager.RefreshCatalog()
	roster := manager.ServiceCatalogConnectionViews(manager.GetAcpServers())
	snapshot := MCPConnectionSnapshot{Connections: roster, Services: manager.ServiceCatalogViews(), Credentials: manager.APIKeyCredentialViews(), Diagnostics: manager.ServiceCatalogDiagnostics()}
	return responseSuccess(nil, command, snapshot)
}

// HandleSetMCPStaticToken installs an endpoint-pinned credential and verifies it.
func (w *Worker) HandleSetMCPStaticToken(payload json.RawMessage) DaemonResponse {
	const command = "set_mcp_static_token"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var input struct {
		Server *string `json:"server"`
		Token  *string `json:"token"`
	}
	if err := json.Unmarshal(payload, &input); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	if input.Server == nil {
		return responseFailure(nil, command, command+" requires a server", nil)
	}
	if input.Token == nil {
		return responseFailure(nil, command, command+" requires a token", nil)
	}
	manager, failure := w.mcpManager(command)
	if failure != nil {
		return *failure
	}
	outcome, err := manager.InstallStaticToken(*input.Server, *input.Token)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	manager.NoteUsage("paste-install", *input.Server)
	return responseSuccess(nil, command, map[string]any{"server": *input.Server, "endpoint": outcome.Endpoint, "verified": outcome.Verified, "toolCount": outcome.ToolCount, "error": outcome.Error})
}

// HandleRemoveMCPConnection removes a connection credential and its endpoint pin.
func (w *Worker) HandleRemoveMCPConnection(payload json.RawMessage) DaemonResponse {
	const command = "remove_mcp_connection"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var input struct {
		Server *string `json:"server"`
	}
	if err := json.Unmarshal(payload, &input); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	if input.Server == nil {
		return responseFailure(nil, command, command+" requires a server", nil)
	}
	manager, failure := w.mcpManager(command)
	if failure != nil {
		return *failure
	}
	removed, err := manager.RemoveConnection(*input.Server)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	return responseSuccess(nil, command, map[string]any{"server": *input.Server, "removed": removed})
}
