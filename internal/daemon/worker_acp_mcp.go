package daemon

import (
	"encoding/json"

	"github.com/csmoke66/beehive/internal/core"
)

func (w *Worker) replaceAcpMCPManager() *core.MCPManager {
	if provider, ok := w.Engine.(mcpManagerProvider); ok {
		if manager := provider.ACPMCPManager(); manager != nil {
			return manager
		}
	}
	w.lockCore()
	defer w.unlockCore()
	if w.acpMCP == nil {
		w.acpMCP = core.NewMCPManager(core.MCPManagerOptions{})
	}
	return w.acpMCP
}

// HandleReplaceAcpMcpServers replaces the worker's owner-fenced ACP MCP server set.
func (w *Worker) HandleReplaceAcpMcpServers(payload json.RawMessage) DaemonResponse {
	const command = "replace_acp_mcp_servers"
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(payload, &fields)
	var ownerID string
	_ = json.Unmarshal(fields["ownerId"], &ownerID)
	if ownerID == "" {
		return responseFailure(nil, command, "ACP MCP owner id is required", nil)
	}
	var servers []core.AcpMcpServerConfig
	if raw, ok := fields["servers"]; ok {
		if err := json.Unmarshal(raw, &servers); err != nil {
			servers = nil
		}
	}
	if len(servers) > 0 {
		w.lockCore()
		busy := w.Core != nil && w.Core.Busy
		w.unlockCore()
		if busy {
			return responseFailure(nil, command, "Cannot replace ACP MCP servers while the agent is running", nil)
		}
	}
	manager := w.replaceAcpMCPManager()
	if _, err := manager.ReplaceAcpServers(servers, ownerID); err != nil {
		if manager.CanReleaseAcpServers(ownerID) {
			_, _ = manager.ReplaceAcpServers(nil, ownerID)
		}
		return responseFailure(nil, command, err.Error(), nil)
	}
	return responseSuccess(nil, command, nil)
}
