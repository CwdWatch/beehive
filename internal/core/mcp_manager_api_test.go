package core

import "testing"

func TestMCPManagerACPServerOwnership(t *testing.T) {
	manager := NewMCPManager(MCPManagerOptions{})
	server := AcpMcpServerConfig{Type: "stdio", Name: "server", Command: "cmd", Args: []string{"--flag"}, Env: map[string]string{"TOKEN": "value"}}
	changed, err := manager.ReplaceAcpServers([]AcpMcpServerConfig{server}, "client-a")
	if err != nil || !changed {
		t.Fatalf("replace initial servers = %v, %v", changed, err)
	}
	if !manager.CanReleaseAcpServers("client-a") || manager.CanReleaseAcpServers("client-b") {
		t.Fatal("owner fence did not preserve the active owner")
	}
	if changed, err := manager.ReplaceAcpServers(nil, "client-b"); err != nil || changed {
		t.Fatalf("stale owner clear = %v, %v", changed, err)
	}
	if _, err := manager.ReplaceAcpServers([]AcpMcpServerConfig{server}, "client-b"); err == nil {
		t.Fatal("non-owner replaced ACP servers")
	}
	got := manager.GetAcpServers()
	got[0].Args[0] = "mutated"
	got[0].Env["TOKEN"] = "mutated"
	stored := manager.GetAcpServers()[0]
	if stored.Args[0] != "--flag" || stored.Env["TOKEN"] != "value" {
		t.Fatalf("returned ACP config aliased manager state: %+v", stored)
	}
	changed, err = manager.ReplaceAcpServers(nil, "client-a")
	if err != nil || !changed || len(manager.GetAcpServers()) != 0 {
		t.Fatalf("owner clear = %v, %v; servers=%v", changed, err, manager.GetAcpServers())
	}
	if !manager.CanReleaseAcpServers("client-b") {
		t.Fatal("owner fence remained after release")
	}
}

func TestMCPManagerACPServerRejectsEmptyAndDuplicateNames(t *testing.T) {
	manager := NewMCPManager(MCPManagerOptions{})
	if _, err := manager.ReplaceAcpServers(nil, ""); err == nil {
		t.Fatal("empty owner id accepted")
	}
	duplicate := []AcpMcpServerConfig{{Name: "same"}, {Name: "same"}}
	if _, err := manager.ReplaceAcpServers(duplicate, "client"); err == nil {
		t.Fatal("duplicate server names accepted")
	}
	if len(manager.GetAcpServers()) != 0 {
		t.Fatal("invalid replacement changed server state")
	}
}

func TestMCPManagerRosterAndStatus(t *testing.T) {
	manager := NewMCPManager(MCPManagerOptions{})
	manager.integrations = map[string]ResolvedIntegration{
		"custom": {Server: "custom", Label: "Custom", Config: McpServerConfig{Type: "stdio"}, UserDeclared: true},
	}
	status := manager.ListStatus()
	if len(status) != 1 || status[0].Server != "custom" || !status[0].Enabled {
		t.Fatalf("status rows = %+v", status)
	}
	roster := manager.ConnectionRoster()
	if len(roster) != 1 || roster[0].Server != "custom" || !roster[0].Connected || !roster[0].Generic || roster[0].AuthKind != "stdio" {
		t.Fatalf("connection roster = %+v", roster)
	}
}
