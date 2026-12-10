package daemon

import (
	"context"
	"encoding/json"

	"github.com/csmoke66/beehive/internal/core"
)

func (w *Worker) replaceAcpMCPManager() (*core.MCPManager, error) {
	if provider, ok := w.Engine.(mcpManagerProvider); ok {
		if manager := provider.ACPMCPManager(); manager != nil {
			return manager, nil
		}
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	var manager *core.MCPManager
	if err := loop.Do(context.Background(), func(*SessionCore) error { manager = w.acpMCP; return nil }); err != nil {
		return nil, err
	}
	if manager != nil {
		return manager, nil
	}
	candidate := core.NewMCPManager(core.MCPManagerOptions{})
	if err := loop.Do(context.Background(), func(*SessionCore) error {
		if w.acpMCP == nil {
			w.acpMCP = candidate
		}
		manager = w.acpMCP
		return nil
	}); err != nil {
		return nil, err
	}
	return manager, nil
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
		if w.coreSnapshot().Busy {
			return responseFailure(nil, command, "Cannot replace ACP MCP servers while the agent is running", nil)
		}
	}
	manager, err := w.replaceAcpMCPManager()
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	if _, err := manager.ReplaceAcpServers(servers, ownerID); err != nil {
		if manager.CanReleaseAcpServers(ownerID) {
			_, _ = manager.ReplaceAcpServers(nil, ownerID)
		}
		return responseFailure(nil, command, err.Error(), nil)
	}
	return responseSuccess(nil, command, nil)
}
