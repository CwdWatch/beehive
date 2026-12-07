package daemon

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestGetMCPConnectionsReturnsConnectionRoster(t *testing.T) {
	manager := core.NewMCPManager(core.MCPManagerOptions{GetUserServers: func() map[string]core.McpServerConfig {
		return map[string]core.McpServerConfig{"fixture": {Type: "stdio", Command: "fixture"}}
	}})
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, &workerAcpMcpEngineFake{manager: manager})
	worker.Core.Created = true
	response := worker.DispatchCommand(context.Background(), "get_mcp_connections", nil)
	if !response.Success {
		t.Fatalf("response: %+v", response)
	}
	fields := workerResponseDataObject(t, response)
	var roster []core.McpConnectionEntry
	if err := json.Unmarshal(fields["connections"], &roster); err != nil {
		t.Fatal(err)
	}
	for _, row := range roster {
		if row.Server == "fixture" {
			if !row.Connected || !row.Generic || !row.UserDeclared || row.Transport != "stdio" || row.AuthKind != "stdio" {
				t.Fatalf("fixture roster row: %+v", row)
			}
			return
		}
	}
	t.Fatalf("fixture missing from roster: %s", fields["connections"])
}
